package discordchannels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	guildID      = "10000"
	callerID     = "20000"
	botID        = "30000"
	callerRole   = "40000"
	botRole      = "50000"
	choiceRole   = "60000"
	existingRoom = "70000"
	newRoom      = "80000"
)

type simulation struct {
	audit   []map[string]any
	lose    string
	t       *testing.T
	roles   map[string]role
	rooms   map[string]channel
	members map[string]member
	writes  []string
	owner   string
	fail    func(string) int
}

func fixture(t *testing.T) (Client, *simulation) {
	t.Helper()
	s := &simulation{t: t, owner: "90000", roles: map[string]role{}, rooms: map[string]channel{}, members: map[string]member{}}
	s.addRole(guildID, 0, view)
	s.addRole(callerRole, 5, manageChannels|manageRoles)
	s.addRole(botRole, 7, manageChannels|manageRoles)
	for id, rank := range map[string]string{callerID: callerRole, botID: botRole} {
		m := member{Roles: []string{rank}}
		m.User.ID = id
		m.User.Bot = id == botID
		s.members[id] = m
	}
	text := 0
	s.rooms[existingRoom] = channel{ID: existingRoom, Name: "avant", Type: &text, GuildID: guildID, Overwrites: []overwrite{}}
	return Client{HTTP: &http.Client{Transport: s}, Catalog: Catalog{Path: filepath.Join(t.TempDir(), "interets.json"), Guild: guildID}, BotID: botID, Token: "test"}, s
}

func (s *simulation) addRole(id string, position int, permissions uint64) {
	managed := false
	s.roles[id] = role{ID: id, Position: &position, Managed: &managed, Permissions: strconv.FormatUint(permissions, 10)}
}

func (s *simulation) RoundTrip(r *http.Request) (*http.Response, error) {
	s.t.Helper()
	if r.URL.Host != "discord.com" || r.Header.Get("Authorization") != "Bot test" {
		s.t.Fatal("unexpected destination or identity")
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v10")
	op := r.Method + " " + path
	if r.Method != "GET" {
		s.writes = append(s.writes, op)
	}
	status := 200
	if s.fail != nil {
		status = s.fail(op)
	}
	var data any
	switch {
	case status != 200:
	case op == "GET /users/@me":
		data = map[string]any{"id": botID, "bot": true}
	case op == "GET /guilds/"+guildID:
		roles := []role{}
		for _, v := range s.roles {
			roles = append(roles, v)
		}
		data = map[string]any{"id": guildID, "owner_id": s.owner, "roles": roles}
	case strings.HasPrefix(op, "GET /guilds/"+guildID+"/members/"):
		data = s.members[strings.TrimPrefix(path, "/guilds/"+guildID+"/members/")]
	case strings.HasPrefix(op, "PATCH /guilds/"+guildID+"/members/"):
		id := strings.TrimPrefix(path, "/guilds/"+guildID+"/members/")
		m, ok := s.members[id]
		var fields map[string]time.Time
		if !ok || json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 1 || r.Header.Get("X-Audit-Log-Reason") != "eris-timeout-"+callerID {
			s.t.Fatal("invalid timeout request", id, fields)
		}
		until := fields["communication_disabled_until"]
		if until.IsZero() {
			s.t.Fatal("missing timeout deadline")
		}
		m.Timeout = &until
		s.members[id], data = m, m
	case op == "GET /guilds/"+guildID+"/channels":
		rooms := []channel{}
		for _, v := range s.rooms {
			rooms = append(rooms, v)
		}
		data = rooms
	case op == "GET /guilds/"+guildID+"/audit-logs":
		if r.URL.Query().Get("user_id") != botID {
			s.t.Fatal("unexpected audit scope")
		}
		data = map[string]any{"audit_log_entries": s.audit}
	case op == "POST /guilds/"+guildID+"/roles":
		var input struct {
			Name, Permissions  string
			Mentionable, Hoist bool
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.Name != "Musique" || input.Permissions != "0" || input.Mentionable || input.Hoist {
			s.t.Fatal("unsafe role payload", input)
		}
		s.audit = append(s.audit, map[string]any{"action_type": 30, "user_id": botID, "reason": r.Header.Get("X-Audit-Log-Reason"), "target_id": choiceRole})
		s.addRole(choiceRole, 1, 0)
		data = s.roles[choiceRole]
	case op == "POST /guilds/"+guildID+"/channels":
		var ch channel
		if json.NewDecoder(r.Body).Decode(&ch) != nil || ch.Type == nil || *ch.Type != 0 {
			s.t.Fatal("invalid creation")
		}
		ch.ID, ch.GuildID = newRoom, guildID
		if ch.Overwrites == nil {
			ch.Overwrites = []overwrite{}
		}
		s.rooms[ch.ID] = ch
		s.audit = append(s.audit, map[string]any{"action_type": 10, "user_id": botID, "reason": r.Header.Get("X-Audit-Log-Reason"), "target_id": ch.ID})
		data = ch
	case strings.HasPrefix(op, "GET /channels/"):
		ch, ok := s.rooms[strings.TrimPrefix(path, "/channels/")]
		if !ok {
			status = 404
		}
		data = ch
	case strings.HasPrefix(op, "PATCH /channels/"):
		var input struct{ Name string }
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			s.t.Fatal("invalid rename")
		}
		ch := s.rooms[strings.TrimPrefix(path, "/channels/")]
		ch.Name = input.Name
		s.rooms[ch.ID] = ch
		data = ch
	case strings.HasPrefix(op, "PUT /channels/"):
		parts := strings.Split(strings.TrimPrefix(path, "/channels/"), "/")
		if len(parts) != 3 || parts[1] != "permissions" {
			s.t.Fatal("unexpected overwrite path", path)
		}
		var w overwrite
		if json.NewDecoder(r.Body).Decode(&w) != nil || w.ID != "" {
			s.t.Fatal("invalid permission payload")
		}
		w.ID = parts[2]
		ch := s.rooms[parts[0]]
		ch.Overwrites = slices.DeleteFunc(ch.Overwrites, func(old overwrite) bool { return old.ID == w.ID && old.Type == w.Type })
		ch.Overwrites = append(ch.Overwrites, w)
		s.rooms[ch.ID] = ch
		status = 204
	default:
		s.t.Fatal("unexpected operation", op)
	}
	if s.lose == op {
		s.lose = ""
		return nil, io.ErrUnexpectedEOF
	}
	body, err := json.Marshal(data)
	if err != nil {
		s.t.Fatal(err)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
}

func TestCreatePublishReopenAttachAndRename(t *testing.T) {
	c, s := fixture(t)
	cmd := Request{Operation: "creer", Name: "Concerts", Interest: "Musique"}
	if _, err := c.Manage(t.Context(), callerID, cmd); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.writes, []string{"POST /guilds/10000/roles", "POST /guilds/10000/channels"}) {
		t.Fatal(s.writes)
	}
	reopened := Catalog{Guild: guildID, Path: c.Catalog.Path}
	items, err := reopened.Choices()
	if err != nil || len(items) != 1 || items[0].RoleID != choiceRole || items[0].ChannelID != newRoom || items[0].Label != "Musique" {
		t.Fatal(items, err)
	}
	room := s.rooms[newRoom]
	if !interestVisible(room, guildID, choiceRole) {
		t.Fatal("channel initially exposed")
	}
	a, err := c.authority(t.Context(), callerID)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := member{}
	if a.permissions(ordinary, &room)&view != 0 {
		t.Fatal("visible before selection")
	}
	ordinary.Roles = []string{items[0].RoleID}
	if a.permissions(ordinary, &room)&view == 0 {
		t.Fatal("selection gives no access")
	}
	// Keep unrelated member permissions and other bits on the affected role.
	ch := s.rooms[existingRoom]
	other := overwrite{ID: "71000", Type: 1, Allow: 1 << 11}
	ch.Overwrites = []overwrite{other, {ID: choiceRole, Allow: 1 << 16}, {ID: guildID, Allow: view, Deny: 1 << 15}}
	s.rooms[ch.ID] = ch
	attach := Request{Operation: "rattacher", Channel: ch.ID, Interest: "musique"}
	if _, err = c.Manage(t.Context(), callerID, attach); err != nil {
		t.Fatal(err)
	}
	ch = s.rooms[ch.ID]
	if !interestVisible(ch, guildID, choiceRole) || !slices.Contains(ch.Overwrites, other) || getOverwrite(ch, choiceRole, 0).Allow != view|1<<16 || getOverwrite(ch, guildID, 0).Deny != view|1<<15 {
		t.Fatal(ch.Overwrites)
	}
	// The ordinary admin lost view after opt-in was enabled; the owner can recheck idempotently.
	s.owner = callerID
	n := len(s.writes)
	if _, err = c.Manage(t.Context(), callerID, attach); err != nil || len(s.writes) != n {
		t.Fatal(err, s.writes)
	}
	if _, err = c.Manage(t.Context(), callerID, Request{Operation: "renommer", Channel: ch.ID, Name: "Festival"}); err != nil || s.rooms[ch.ID].Name != "festival" {
		t.Fatal(err)
	}
	if roles, _ := reopened.Choices(); len(roles) != 1 {
		t.Fatal(roles)
	}
}

func TestPermissionsDenyBeforeMutation(t *testing.T) {
	for _, scenario := range []string{"caller cannot create", "bot cannot create", "caller cannot create role", "bot cannot create role", "hidden from caller", "channel denies bot", "role above caller", "role above bot", "managed role", "privileged role", "staff overwrite", "wrong guild", "timeout", "panel", "unverified bot"} {
		t.Run(scenario, func(t *testing.T) {
			c, s := fixture(t)
			cmd := Request{Operation: "rattacher", Channel: existingRoom, Interest: "Musique"}
			ch := s.rooms[existingRoom]
			switch scenario {
			case "caller cannot create", "bot cannot create":
				cmd = Request{Operation: "creer", Name: "concerts", Interest: "Musique"}
				id := callerRole
				if scenario == "bot cannot create" {
					id = botRole
				}
				s.addRole(id, 6, manageRoles)
			case "caller cannot create role":
				s.addRole(callerRole, 5, manageChannels)
				ch.Overwrites = []overwrite{{ID: callerID, Type: 1, Allow: manageRoles}}
			case "bot cannot create role":
				s.addRole(botRole, 7, manageChannels)
				ch.Overwrites = []overwrite{{ID: botID, Type: 1, Allow: manageRoles}}
			case "hidden from caller":
				ch.Overwrites = []overwrite{{ID: callerID, Type: 1, Deny: view}}
			case "channel denies bot":
				ch.Overwrites = []overwrite{{ID: botRole, Deny: manageRoles}}
			case "role above caller", "role above bot", "managed role", "privileged role", "staff overwrite":
				c.Catalog.Seed = []Interest{{Key: "musique", Label: "Musique", RoleID: choiceRole, ChannelID: existingRoom}}
				s.addRole(choiceRole, 1, 0)
				if scenario == "role above caller" {
					s.addRole(callerRole, 1, admin)
				}
				if scenario == "role above bot" {
					s.owner = callerID
					s.addRole(botRole, 1, admin)
				}
				if scenario == "managed role" {
					*s.roles[choiceRole].Managed = true
				}
				if scenario == "staff overwrite" {
					ch.Overwrites = []overwrite{{ID: choiceRole, Allow: manageRoles}}
				}
				if scenario == "privileged role" {
					s.addRole(choiceRole, 1, admin)
				}
			case "wrong guild":
				ch.GuildID = "99999"
			case "timeout":
				m := s.members[callerID]
				m.Pending = true
				s.members[callerID] = m
			case "panel":
				c.Catalog.PanelID = existingRoom
			case "unverified bot":
				c.BotID = "39999"
			}
			s.rooms[existingRoom] = ch
			if _, err := c.Manage(t.Context(), callerID, cmd); err == nil || len(s.writes) != 0 {
				t.Fatal(scenario, err, s.writes)
			}
		})
	}
}

func TestRoleRecoveryAndUncertainChannel(t *testing.T) {
	c, s := fixture(t)
	cmd := Request{Operation: "creer", Name: "concerts", Interest: "Musique"}
	s.fail = func(op string) int {
		if op == "POST /guilds/10000/channels" {
			return 403
		}
		return 200
	}
	if _, err := c.Manage(t.Context(), callerID, cmd); err == nil {
		t.Fatal("failure not reported")
	}
	if items, err := c.Catalog.Choices(); err != nil || len(items) != 0 {
		t.Fatal("exposed partial choice", items, err)
	}
	s.fail = func(op string) int {
		if op == "GET /channels/"+newRoom {
			return 503
		}
		return 200
	}
	if _, err := c.Manage(t.Context(), callerID, cmd); !errors.Is(err, unknown) {
		t.Fatal(err)
	}
	n := len(s.writes)
	s.fail = nil
	if _, err := c.Manage(t.Context(), callerID, cmd); err != nil || len(s.writes) != n {
		t.Fatal(err, s.writes)
	}
	rolePosts := 0
	for _, w := range s.writes {
		if w == "POST /guilds/10000/roles" {
			rolePosts++
		}
	}
	if rolePosts != 1 {
		t.Fatal("duplicate role", s.writes)
	}
}

func TestUnknownRolePostIsNotRepeated(t *testing.T) {
	c, s := fixture(t)
	s.fail = func(op string) int {
		if op == "POST /guilds/10000/roles" {
			return 502
		}
		return 200
	}
	cmd := Request{Operation: "rattacher", Channel: existingRoom, Interest: "Musique"}
	if _, err := c.Manage(context.Background(), callerID, cmd); err == nil {
		t.Fatal("missing error")
	}
	if _, err := c.Manage(t.Context(), callerID, cmd); !errors.Is(err, unknown) || len(s.writes) != 1 {
		t.Fatal(err, s.writes)
	}
}

func TestParseDirectMemberInstructions(t *testing.T) {
	for s, want := range map[string]Request{
		"Crée le salon concerts pour le centre d’intérêt « Musique »": {Operation: "creer", Name: "concerts", Interest: "Musique"},
		"Peux-tu créer un salon concerts pour le centre Musique ?":    {Operation: "creer", Name: "concerts", Interest: "Musique"},
		"Rattache <#70000> au centre Musique":                         {Operation: "rattacher", Channel: existingRoom, Interest: "Musique"},
		"Renomme le salon <#70000> en festival":                       {Operation: "renommer", Channel: existingRoom, Name: "festival"},
	} {
		if got, ok := Parse(s); !ok || got != want {
			t.Fatal(s, got, ok)
		}
	}
	for _, s := range []string{"Ne crée pas le salon concerts", "Crée le salon concerts\net renomme général", "> Crée le salon concerts", "Rattache #inconnu au centre Musique"} {
		if _, ok := Parse(s); ok {
			t.Fatal("ambiguous request accepted", s)
		}
	}
}

func TestRecoverLostCreateReceiptsFromDiscordAudit(t *testing.T) {
	for _, operation := range []string{"roles", "channels"} {
		t.Run(operation, func(t *testing.T) {
			c, s := fixture(t)
			s.addRole(botRole, 7, admin)
			s.lose = "POST /guilds/" + guildID + "/" + operation
			cmd := Request{Operation: "creer", Name: "concerts", Interest: "Musique"}
			if _, err := c.Manage(t.Context(), callerID, cmd); !errors.Is(err, unknown) {
				t.Fatal(err)
			}
			if items, _ := c.Catalog.Choices(); len(items) != 0 {
				t.Fatal("premature publication")
			}
			if _, err := c.Manage(t.Context(), callerID, cmd); err != nil {
				t.Fatal(err)
			}
			if len(s.writes) != 2 {
				t.Fatal("replayed mutation", s.writes)
			}
			items, err := c.Catalog.Choices()
			if err != nil || len(items) != 1 || items[0].RoleID != choiceRole || items[0].ChannelID != newRoom {
				t.Fatal(items, err)
			}
		})
	}
}

func TestChannelOverwritePrecedenceAndConcurrentRequest(t *testing.T) {
	c, s := fixture(t)
	ch := s.rooms[existingRoom]
	s.addRole("41000", 3, 0)
	m := s.members[callerID]
	m.Roles = append(m.Roles, "41000")
	s.members[callerID] = m
	ch.Overwrites = []overwrite{{ID: guildID, Deny: manageChannels}, {ID: callerRole, Deny: manageChannels}, {ID: "41000", Allow: manageChannels}, {ID: botRole, Allow: manageChannels}, {ID: callerID, Type: 1, Deny: manageChannels}}
	s.rooms[ch.ID] = ch
	cmd := Request{Operation: "renommer", Channel: ch.ID, Name: "apres"}
	if _, err := c.Manage(t.Context(), callerID, cmd); !errors.Is(err, denied) || len(s.writes) != 0 {
		t.Fatal(err, s.writes)
	}
	ch.Overwrites = ch.Overwrites[:len(ch.Overwrites)-1]
	s.rooms[ch.ID] = ch
	release, err := c.Catalog.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Manage(t.Context(), callerID, cmd); err == nil || len(s.writes) != 0 {
		t.Fatal("concurrent write", s.writes)
	}
	release()
	if _, err = c.Manage(t.Context(), callerID, cmd); err != nil || s.rooms[ch.ID].Name != "apres" {
		t.Fatal(err)
	}
}
