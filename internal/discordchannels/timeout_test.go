package discordchannels

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	targetID   = "81000"
	targetRole = "82000"
	memberPath = "/guilds/" + guildID + "/members/" + targetID
)

func timeoutFixture(t *testing.T) (Client, *simulation) {
	t.Helper()
	c, s := fixture(t)
	c.Catalog = Catalog{Guild: guildID}
	s.addRole(callerRole, 5, moderateMembers)
	s.addRole(botRole, 7, moderateMembers)
	s.addRole(targetRole, 2, 0)
	m := member{Roles: []string{targetRole}}
	m.User.ID = targetID
	s.members[targetID] = m
	return c, s
}

func TestParseTimeout(t *testing.T) {
	for _, tc := range []struct {
		text string
		want time.Duration
	}{
		{"Mets <@81000> en sourdine pendant 10 minutes", 10 * time.Minute},
		{", peux-tu mettre en sourdine <@!81000> pour 28 jours ?", maxTimeout},
		{"Mettez <@81000> en sourdine 2h.", 2 * time.Hour},
		{"Mets en sourdine <@81000> 1 seconde", time.Second},
		{"Mets <@81000> en sourdine", 0},
		{"Mets <@81000> en sourdine 29 jours", 0},
		{"Mets <@81000> en sourdine 0 min", 0},
		{"Mets <@81000> en sourdine -2 minutes", 0},
		{"Mets <@81000> en sourdine 18446744073709551615 h", 0},
		{"Mets en sourdine <@&81000> 1 h", 0},
		{"Mets @everyone en sourdine 1 h", 0},
		{"Mets Alex en sourdine 1 h", 0},
		{"Mets <@81000> en sourdine 1 h et <@90000> aussi", 0},
	} {
		r, matched := ParseTimeout(tc.text)
		if !matched || r.Duration != tc.want || (tc.want != 0 && r.Target != targetID) || (tc.want == 0 && r.Target != "") {
			t.Errorf("%q: got %+v, matched %v", tc.text, r, matched)
		}
	}
	for _, indirect := range []string{"Ne mets pas <@81000> en sourdine 1 h", "Il dit « Mets <@81000> en sourdine 1 h »", "> Mets <@81000> en sourdine 1 h", "Mets <@81000> en sourdine 1 h\nsi je confirme", "Bannis <@81000>", "Oui, lui aussi"} {
		if r, _ := ParseTimeout(indirect); r.Target != "" {
			t.Errorf("unexpected target for %q: %+v", indirect, r)
		}
	}
}

func TestTimeoutVerifiedOnce(t *testing.T) {
	for _, scenario := range []string{"ordinary moderator", "guild owner", "equal positions older role", "lost PATCH response"} {
		t.Run(scenario, func(t *testing.T) {
			c, s := timeoutFixture(t)
			switch scenario {
			case "guild owner":
				s.owner = callerID
				s.addRole(callerRole, 1, 0)
			case "equal positions older role":
				s.addRole(targetRole, 5, 0)
			case "lost PATCH response":
				s.lose = "PATCH " + memberPath
			}
			targetReads := 0
			s.fail = func(op string) int {
				if op == "GET "+memberPath {
					targetReads++
				}
				return 200
			}
			start := time.Now().Truncate(time.Millisecond)
			r := TimeoutRequest{Target: targetID, Duration: 10 * time.Minute}
			result, err := c.Timeout(t.Context(), callerID, r)
			until := s.members[targetID].Timeout
			if err != nil || until == nil || until.Before(start.Add(r.Duration)) || until.After(time.Now().Add(r.Duration)) || targetReads != 2 || !slices.Equal(s.writes, []string{"PATCH " + memberPath}) {
				t.Fatal(result, err, until, targetReads, s.writes)
			}
			if !strings.Contains(result, fmt.Sprintf("<t:%d:F>", until.Unix())) || !strings.Contains(result, "<@"+targetID+">") {
				t.Fatal(result)
			}
			// A repeated or different request must leave the observed deadline alone.
			r.Duration = maxTimeout
			result, err = c.Timeout(t.Context(), callerID, r)
			if err != nil || !strings.Contains(result, "déjà en sourdine") || !s.members[targetID].Timeout.Equal(*until) || len(s.writes) != 1 {
				t.Fatal(result, err, s.writes)
			}
		})
	}
}

func TestTimeoutDeniedBeforePatch(t *testing.T) {
	for _, tc := range []struct{ scenario, reason string }{
		{"caller permission", "vous manque"}, {"bot permission", "manque à Eris"},
		{"caller too low", "Votre rôle"}, {"admin cannot outrank", "Votre rôle"},
		{"bot too low for owner", "rôle le plus élevé d’Eris"}, {"same highest role", "Votre rôle"},
		{"same position newer role", "Votre rôle"}, {"unknown target role", "vérifier le membre ciblé"},
		{"target is owner", "propriétaire"}, {"target is admin", "Administrateur"},
		{"target is bot", "humain"}, {"target is Eris", "autre membre"}, {"self", "autre membre"},
		{"target absent", "404"}, {"wrong target returned", "vérifier le membre ciblé"},
		{"caller timed out", "vérifier les membres"}, {"wrong bot", "identité du bot"},
		{"no duration", "durée"}, {"duration over limit", "durée"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			c, s := timeoutFixture(t)
			r := TimeoutRequest{Target: targetID, Duration: time.Minute}
			m := s.members[targetID]
			switch tc.scenario {
			case "caller permission":
				s.addRole(callerRole, 5, manageRoles)
			case "bot permission":
				s.addRole(botRole, 7, manageRoles)
			case "caller too low":
				s.addRole(targetRole, 6, 0)
			case "admin cannot outrank":
				s.addRole(callerRole, 1, admin)
			case "bot too low for owner":
				s.owner = callerID
				s.addRole(botRole, 1, admin)
			case "same highest role":
				m.Roles = append(m.Roles, callerRole)
			case "same position newer role":
				s.addRole("39000", 5, 0)
				m.Roles = append(m.Roles, "39000")
			case "unknown target role":
				m.Roles = []string{"99999"}
			case "target is owner":
				s.owner = targetID
			case "target is admin":
				s.addRole(targetRole, 1, admin)
			case "target is bot":
				m.User.Bot = true
			case "target is Eris":
				r.Target = botID
			case "self":
				r.Target = callerID
			case "target absent":
				s.fail = func(op string) int {
					if op == "GET "+memberPath {
						return 404
					}
					return 200
				}
			case "wrong target returned":
				m.User.ID = callerID
			case "caller timed out":
				caller := s.members[callerID]
				until := time.Now().Add(time.Hour)
				caller.Timeout = &until
				s.members[callerID] = caller
			case "wrong bot":
				c.BotID = "99999"
			case "no duration":
				r.Duration = 0
			case "duration over limit":
				r.Duration = maxTimeout + time.Second
			}
			s.members[targetID] = m
			result, err := c.Timeout(t.Context(), callerID, r)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || result != "" || len(s.writes) != 0 {
				t.Fatal(result, err, s.writes)
			}
		})
	}
}

func TestTimeoutDoesNotConfirmUnverifiedWrite(t *testing.T) {
	for _, scenario := range []string{"Discord rejected", "deadline differs", "readback unavailable", "ambiguous write"} {
		t.Run(scenario, func(t *testing.T) {
			c, s := timeoutFixture(t)
			s.fail = func(op string) int {
				if op == "PATCH "+memberPath {
					switch scenario {
					case "Discord rejected":
						return 403
					case "ambiguous write":
						return 503
					}
				}
				if op == "GET "+memberPath && len(s.writes) > 0 {
					switch scenario {
					case "readback unavailable":
						return 503
					case "deadline differs":
						m := s.members[targetID]
						other := m.Timeout.Add(time.Hour)
						m.Timeout = &other
						s.members[targetID] = m
					}
				}
				return 200
			}
			result, err := c.Timeout(t.Context(), callerID, TimeoutRequest{Target: targetID, Duration: time.Minute})
			var want string
			switch scenario {
			case "Discord rejected":
				want = "HTTP 403"
			case "deadline differs":
				want = fmt.Sprintf("<t:%d:F>", s.members[targetID].Timeout.Unix())
			case "readback unavailable":
				want = "relecture du membre a échoué"
			case "ambiguous write":
				want = "aucune sourdine active"
			}
			if result != "" || err == nil || !strings.Contains(err.Error(), want) || len(s.writes) != 1 {
				t.Fatal(result, err, s.writes)
			}
		})
	}
}
