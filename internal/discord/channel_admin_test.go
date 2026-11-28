package discord

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignedErisCreationIsSelectableFromPanelAndSlash(t *testing.T) {
	body := strings.Replace(interestSlash, `"name":"salons"`, `"name":"eris","options":[{"name":"message","type":3,"value":"Crée le salon concerts pour le centre Musique"}]`, 1)
	b, req, fixture := signedInterest(t, body)
	stateFile := filepath.Join(t.TempDir(), "interets.json")
	b.Config.DiscordInterests = nil
	b.Config.DiscordInterestsStateFile = stateFile
	roleCreated := false
	channel := ""
	b.Client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/users/@me":
			return botResponse(200, `{"id":"12345","bot":true}`), nil
		case "GET /api/v10/guilds/23456":
			roles := `{"id":"23456","permissions":"1024","position":0,"managed":false},{"id":"34568","permissions":"8","position":20,"managed":false}`
			if roleCreated {
				roles += `,{"id":"56780","permissions":"0","position":1,"managed":false}`
			}
			return botResponse(200, `{"id":"23456","owner_id":"11111","roles":[`+roles+"]}"), nil
		case "GET /api/v10/guilds/23456/members/12345":
			return botResponse(200, `{"user":{"id":"12345","bot":true},"roles":["34568"]}`), nil
		case "GET /api/v10/guilds/23456/members/11111":
			return botResponse(200, `{"user":{"id":"11111"},"roles":[]}`), nil
		case "GET /api/v10/guilds/23456/channels":
			return botResponse(200, "[]"), nil
		case "POST /api/v10/guilds/23456/roles":
			roleCreated = true
			return botResponse(200, `{"id":"56780","permissions":"0","position":1,"managed":false}`), nil
		case "POST /api/v10/guilds/23456/channels":
			var wire map[string]any
			if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
				t.Error(err)
			}
			wire["guild_id"], wire["id"] = "23456", "78901"
			data, _ := json.Marshal(wire)
			channel = string(data)
			return botResponse(201, channel), nil
		case "GET /api/v10/channels/78901":
			return botResponse(200, channel), nil
		default:
			return fixture.roundTrip(r)
		}
	})
	w := httptest.NewRecorder()
	b.Handler().ServeHTTP(w, req)
	b.Wait()
	if w.Code != 202 || !roleCreated || len(fixture.replies) != 1 || !strings.Contains(fixture.replies[0].Content, "vérifié") {
		t.Fatal(w.Code, fixture.replies)
	}
	items, err := b.interestCatalog().Choices()
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	selection := strings.ReplaceAll(interestSet, "REVISION", b.interestRevision(items))
	selection = strings.Replace(selection, `"jeux"`, `"`+items[0].Key+`"`, 1)
	for _, interaction := range []string{interestOpen, interestSlash, selection} {
		bot, r, f := signedInterest(t, interaction)
		bot.Config.DiscordInterests = nil
		bot.Config.DiscordInterestsStateFile = stateFile
		w := httptest.NewRecorder()
		bot.Handler().ServeHTTP(w, r)
		bot.Wait()
		if w.Code != 202 || len(f.replies) != 1 || len(f.replies[0].Components) != 2 {
			t.Fatal(w.Code, f.replies)
		}
		options := f.replies[0].Components[0].Components[0].Options
		if len(options) != 1 || options[0].Label != "Musique" || options[0].Value != items[0].Key {
			t.Fatal(options)
		}
		if interaction == selection && (!f.roles["56780"] || !f.roles["77777"] || !options[0].Default) {
			t.Fatal("member did not receive the published access role", f.roles, options)
		}
	}
}
