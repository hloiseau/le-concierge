package discordchannels

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	moderateMembers = uint64(1 << 40)
	maxTimeout      = 28 * 24 * time.Hour
)

type TimeoutRequest struct {
	Target   string
	Duration time.Duration
}

var timeoutCommand = regexp.MustCompile(`^(?:mets|mettez|mettre) (?:(\S+) en sourdine|en sourdine(?: (\S+))?)(?: (.+))?$`)
var timeoutMention = regexp.MustCompile(`^<@!?([0-9]+)>$`)
var timeoutDuration = regexp.MustCompile(`^(?:(?:pendant|pour) )?([0-9]+) *(s|sec|secondes?|m|min|minutes?|h|heures?|j|jours?)$`)

// An incomplete direct command gets usage help without resolving names or inferring a duration.
func ParseTimeout(message string) (TimeoutRequest, bool) {
	if strings.ContainsAny(message, "\r\n") {
		return TimeoutRequest{}, false
	}
	message = strings.TrimLeft(strings.TrimSpace(message), ",: ")
	if politeRequest.MatchString(message) {
		message = strings.TrimSuffix(politeRequest.ReplaceAllString(message, ""), "?")
	}
	message = strings.TrimRight(strings.TrimSpace(message), ".!")
	match := timeoutCommand.FindStringSubmatch(strings.Join(strings.Fields(strings.ToLower(message)), " "))
	if match == nil {
		return TimeoutRequest{}, false
	}
	target := timeoutMention.FindStringSubmatch(match[1] + match[2])
	duration := timeoutDuration.FindStringSubmatch(match[3])
	if target == nil || !ID(target[1]) || duration == nil {
		return TimeoutRequest{}, true
	}
	unit := time.Second
	switch duration[2][0] {
	case 'm':
		unit = time.Minute
	case 'h':
		unit = time.Hour
	case 'j':
		unit = 24 * time.Hour
	}
	n, err := strconv.ParseUint(duration[1], 10, 64)
	if err != nil || n == 0 || n > uint64(maxTimeout/unit) {
		return TimeoutRequest{}, true
	}
	return TimeoutRequest{Target: target[1], Duration: time.Duration(n) * unit}, true
}

// Discord puts @everyone last and sorts equal positions by the older (smaller) snowflake first.
func (a authority) higherRole(left, right role) bool {
	if left.ID == a.guild || right.ID == a.guild {
		return left.ID != a.guild
	}
	if *left.Position != *right.Position {
		return *left.Position > *right.Position
	}
	leftID, _ := strconv.ParseUint(left.ID, 10, 64)
	rightID, _ := strconv.ParseUint(right.ID, 10, 64)
	return leftID < rightID
}

func (a authority) highestRole(m member) role {
	highest := a.roles[a.guild]
	for _, id := range m.Roles {
		if r := a.roles[id]; a.higherRole(r, highest) {
			highest = r
		}
	}
	return highest
}

func (c Client) Timeout(ctx context.Context, user string, r TimeoutRequest) (string, error) {
	if !ID(r.Target) || r.Duration < time.Second || r.Duration > maxTimeout {
		return "", errors.New("Sélectionnez un membre et indiquez une durée de 1 seconde à 28 jours, par exemple « Mets @membre en sourdine pendant 10 minutes »")
	}
	if r.Target == user || r.Target == c.BotID {
		return "", errors.New("La cible doit être un autre membre humain")
	}
	if err := c.verifyBot(ctx); err != nil {
		return "", fmt.Errorf("Impossible de vérifier l’identité du bot (%w)", err)
	}
	a, err := c.authority(ctx, user)
	if err != nil {
		return "", fmt.Errorf("Impossible de vérifier les membres et les rôles du serveur (%w)", err)
	}
	if a.permissions(a.caller, nil)&moderateMembers == 0 {
		return "", errors.New("Il vous manque la permission « Modérer les membres » sur ce serveur")
	}
	if a.permissions(a.bot, nil)&moderateMembers == 0 {
		return "", errors.New("Il manque à Eris la permission « Modérer les membres » sur ce serveur")
	}
	if r.Target == a.owner {
		return "", errors.New("Le propriétaire du serveur est protégé de la mise en sourdine")
	}
	target, err := c.readMember(ctx, a, r.Target)
	if err != nil {
		return "", fmt.Errorf("Impossible de vérifier le membre ciblé sur ce serveur (%w)", err)
	}
	if target.User.Bot {
		return "", errors.New("La cible doit être un membre humain")
	}
	if a.permissions(target, nil)&admin != 0 {
		return "", errors.New("La permission « Administrateur » protège ce membre de la mise en sourdine")
	}
	rank := a.highestRole(target)
	if user != a.owner && !a.higherRole(a.highestRole(a.caller), rank) {
		return "", errors.New("Votre rôle le plus élevé doit être au-dessus de celui du membre ciblé")
	}
	if !a.higherRole(a.highestRole(a.bot), rank) {
		return "", errors.New("Le rôle le plus élevé d’Eris doit être au-dessus de celui du membre ciblé")
	}
	now := time.Now().UTC()
	if target.Timeout != nil && target.Timeout.After(now) {
		return fmt.Sprintf("<@%s> est déjà en sourdine sur le serveur jusqu’au <t:%d:F>.", r.Target, target.Timeout.Unix()), nil
	}
	until := now.Add(r.Duration).Truncate(time.Millisecond)
	path := "/guilds/" + a.guild + "/members/" + r.Target
	err = c.discordRequest(ctx, "PATCH", path, map[string]time.Time{"communication_disabled_until": until}, nil, "eris-timeout-"+user)
	if errors.Is(err, discordError(403)) {
		return "", errors.New("Discord a refusé la mise en sourdine au moment de l’appliquer (HTTP 403)")
	}
	if rejected(err) {
		return "", err
	}
	// A lost response may follow a successful PATCH. Read the member once and never replay the write.
	observed, err := c.readMember(ctx, a, r.Target)
	if err != nil {
		return "", fmt.Errorf("Discord n’a pas confirmé l’échéance demandée. La relecture du membre a échoué (%w)", err)
	}
	if observed.Timeout == nil || !observed.Timeout.Equal(until) {
		if observed.Timeout != nil && observed.Timeout.After(time.Now()) {
			return "", fmt.Errorf("Discord n’a pas confirmé l’échéance demandée. À la relecture, <@%s> était en sourdine jusqu’au <t:%d:F>", r.Target, observed.Timeout.Unix())
		}
		return "", fmt.Errorf("Discord n’a pas confirmé l’échéance demandée. À la relecture, <@%s> n’avait aucune sourdine active", r.Target)
	}
	return fmt.Sprintf("Mise en sourdine de <@%s> vérifiée sur le serveur jusqu’au <t:%d:F>.", r.Target, observed.Timeout.Unix()), nil
}
