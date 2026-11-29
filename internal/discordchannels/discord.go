package discordchannels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const (
	admin          = uint64(1 << 3)
	manageChannels = uint64(1 << 4)
	view           = uint64(1 << 10)
	manageRoles    = uint64(1 << 28)
)

var denied = errors.New("les droits effectifs du demandeur ou du bot, ou la hiérarchie des rôles, ne permettent pas cette opération")
var unknown = errors.New("résultat non confirmé par Discord. Vérifiez l’état avant de renouveler la demande")

func ID(id string) bool {
	v, e := strconv.ParseUint(id, 10, 64)
	return len(id) >= 5 && e == nil && v != 0 && strconv.FormatUint(v, 10) == id
}

type Client struct {
	HTTP         *http.Client
	Token, BotID string
	Catalog      Catalog
}

type discordError int

func (e discordError) Error() string {
	return fmt.Sprintf("Discord a refusé la requête (HTTP %d)", int(e))
}
func rejected(err error) bool {
	var code discordError
	return errors.As(err, &code) && code >= 400 && code < 500 && code != 408
}

func (c Client) request(ctx context.Context, method, path string, payload, out any) error {
	return c.discordRequest(ctx, method, path, payload, out, "")
}

func (c Client) discordRequest(ctx context.Context, method, path string, payload, out any, receipt string) error {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://discord.com/api/v10"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+c.Token)
	if receipt != "" {
		req.Header.Set("X-Audit-Log-Reason", receipt)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return discordError(resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(b) > 1<<20 || json.Unmarshal(b, out) != nil {
		return unknown
	}
	return nil
}

// Recover only a resource created by this bot for this specific persisted operation.
// A matching display name or an empty audit page is insufficient proof.
func (c Client) recoverPost(ctx context.Context, a authority, action int, receipt string) (string, error) {
	const viewAuditLog = uint64(1 << 7)
	if receipt == "" || a.permissions(a.bot, nil)&viewAuditLog == 0 {
		return "", unknown
	}
	var page struct {
		Entries []struct {
			UserID string `json:"user_id"`
			Target string `json:"target_id"`
			Action int    `json:"action_type"`
			Reason string `json:"reason"`
		} `json:"audit_log_entries"`
	}
	path := fmt.Sprintf("/guilds/%s/audit-logs?user_id=%s&action_type=%d&limit=100", a.guild, c.BotID, action)
	if err := c.request(ctx, "GET", path, nil, &page); err != nil {
		return "", unknown
	}
	id := ""
	for _, e := range page.Entries {
		if e.Action == action && e.UserID == c.BotID && e.Reason == receipt {
			if id != "" || !ID(e.Target) {
				return "", unknown
			}
			id = e.Target
		}
	}
	if id == "" {
		return "", unknown
	}
	return id, nil
}

type role struct {
	ID          string `json:"id"`
	Permissions string `json:"permissions"`
	Position    *int   `json:"position"`
	Managed     *bool  `json:"managed"`
}

type member struct {
	User struct {
		ID  string
		Bot bool
	}
	Roles   []string
	Pending bool
	Timeout *time.Time `json:"communication_disabled_until"`
}

type overwrite struct {
	ID    string `json:"id,omitempty"`
	Type  int    `json:"type"`
	Allow uint64 `json:"allow,string"`
	Deny  uint64 `json:"deny,string"`
}

func (w *overwrite) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID    string  `json:"id"`
		Type  *int    `json:"type"`
		Allow *uint64 `json:"allow,string"`
		Deny  *uint64 `json:"deny,string"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.Type == nil || (*raw.Type != 0 && *raw.Type != 1) || raw.Allow == nil || raw.Deny == nil || *raw.Allow&*raw.Deny != 0 {
		return denied
	}
	*w = overwrite{ID: raw.ID, Type: *raw.Type, Allow: *raw.Allow, Deny: *raw.Deny}
	return nil
}

type channel struct {
	ID, Name   string
	GuildID    string      `json:"guild_id"`
	Type       *int        `json:"type"`
	Overwrites []overwrite `json:"permission_overwrites"`
}

type authority struct {
	guild, owner string
	roles        map[string]role
	caller, bot  member
}

func (c Client) verifyBot(ctx context.Context) error {
	var me struct {
		ID  string
		Bot bool
	}
	if c.Token == "" || !ID(c.BotID) {
		return denied
	}
	if err := c.request(ctx, "GET", "/users/@me", nil, &me); err != nil {
		return err
	}
	if me.ID != c.BotID || !me.Bot {
		return denied
	}
	return nil
}

func (c Client) authority(ctx context.Context, user string) (authority, error) {
	a := authority{guild: c.Catalog.Guild, roles: map[string]role{}}
	var guild struct {
		ID      string
		OwnerID string `json:"owner_id"`
		Roles   []role
	}
	if !ID(a.guild) || !ID(c.BotID) || !ID(user) || user == c.BotID || c.Token == "" {
		return a, denied
	}
	if err := c.request(ctx, "GET", "/guilds/"+a.guild, nil, &guild); err != nil {
		return a, err
	}
	if guild.ID != a.guild || !ID(guild.OwnerID) || len(guild.Roles) == 0 {
		return a, denied
	}
	a.owner = guild.OwnerID
	for _, r := range guild.Roles {
		_, err := strconv.ParseUint(r.Permissions, 10, 64)
		if !ID(r.ID) || err != nil || r.Managed == nil || r.Position == nil || *r.Position < 0 || a.roles[r.ID].ID != "" {
			return a, denied
		}
		a.roles[r.ID] = r
	}
	if a.roles[a.guild].ID == "" {
		return a, denied
	}
	for _, entry := range []struct {
		id string
		m  *member
	}{{user, &a.caller}, {c.BotID, &a.bot}} {
		m, err := c.readMember(ctx, a, entry.id)
		if err != nil {
			return a, err
		}
		if m.User.Bot != (entry.id == c.BotID) || m.Pending || m.Timeout != nil && m.Timeout.After(time.Now()) {
			return a, denied
		}
		*entry.m = m
	}
	return a, nil
}

func (c Client) readMember(ctx context.Context, a authority, id string) (member, error) {
	var m member
	if err := c.request(ctx, "GET", "/guilds/"+a.guild+"/members/"+id, nil, &m); err != nil {
		return member{}, err
	}
	if m.User.ID != id || m.Roles == nil {
		return member{}, denied
	}
	for _, roleID := range m.Roles {
		if a.roles[roleID].ID == "" {
			return member{}, denied
		}
	}
	return m, nil
}

func (a authority) permissions(m member, ch *channel) uint64 {
	var base uint64
	for _, id := range append(slices.Clone(m.Roles), a.guild) {
		bits, _ := strconv.ParseUint(a.roles[id].Permissions, 10, 64)
		base |= bits
	}
	if m.User.ID == a.owner || base&admin != 0 {
		return ^uint64(0)
	}
	if ch == nil {
		return base
	}
	// Discord applies @everyone, aggregated role overwrites, then the member overwrite.
	var allow, deny [3]uint64
	for _, w := range ch.Overwrites {
		level := 0
		switch {
		case w.Type == 0 && w.ID == a.guild:
		case w.Type == 0 && slices.Contains(m.Roles, w.ID):
			level = 1
		case w.Type == 1 && w.ID == m.User.ID:
			level = 2
		default:
			continue
		}
		deny[level] |= w.Deny
		allow[level] |= w.Allow
	}
	for i := range allow {
		base = base&^deny[i] | allow[i]
	}
	return base
}

func (a authority) require(ch *channel, bits uint64) error {
	if ch != nil {
		bits |= view
	}
	if a.permissions(a.caller, ch)&bits != bits || a.permissions(a.bot, ch)&bits != bits {
		return denied
	}
	return nil
}

func (a authority) accessRole(id string) error {
	r, ok := a.roles[id]
	if !ok || r.ID == a.guild || *r.Managed || r.Permissions != "0" {
		return denied
	}
	for _, m := range []member{a.caller, a.bot} {
		if m.User.ID == a.owner {
			continue
		}
		above := slices.ContainsFunc(m.Roles, func(id string) bool { return *a.roles[id].Position > *r.Position })
		if !above {
			return denied
		}
	}
	return nil
}

func (c Client) readChannel(ctx context.Context, id string) (channel, error) {
	var ch channel
	if !ID(id) {
		return ch, denied
	}
	if err := c.request(ctx, "GET", "/channels/"+id, nil, &ch); err != nil {
		return ch, err
	}
	if ch.ID != id || ch.GuildID != c.Catalog.Guild || ch.Type == nil || *ch.Type != 0 || ch.Overwrites == nil {
		return ch, denied
	}
	seen := map[string]bool{}
	for _, w := range ch.Overwrites {
		if !ID(w.ID) || seen[w.ID] {
			return ch, denied
		}
		seen[w.ID] = true
	}
	return ch, nil
}
