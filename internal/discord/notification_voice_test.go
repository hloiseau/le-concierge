package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/eris"
	"github.com/hloiseau/le-concierge/internal/notifications"
)

func TestNotificationsUseRealBotVoiceRouteBeforeDelivery(t *testing.T) {
	const modelReply = "il arrive dans ta bibliothèque 👀"
	secret := strings.Repeat("x", 32)
	b := NewBot(config.Config{BotAPISecret: secret})
	b.Eris.V2, b.Eris.URL = true, "http://model.test"
	generations := 0
	b.Eris.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		generations++
		var req struct {
			Messages []eris.Message
			Tools    json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		prompt := ""
		for _, m := range req.Messages {
			prompt += m.Content
		}
		if len(req.Tools) > 0 || !strings.Contains(prompt, eris.CharacterPersona) || !strings.Contains(prompt, "disponibles_sur_Plex_maintenant") || strings.Contains(prompt, "titre privé") || strings.Contains(prompt, "plex-secret") {
			t.Fatal("wrong writing context")
		}
		return botResponse(200, `{"choices":[{"message":{"role":"assistant","content":"{\"text\":\"il arrive dans ta bibliothèque 👀\"}"}}]}`), nil
	})
	server := httptest.NewServer(b.Handler())
	defer server.Close()
	writer := notifications.BotWriter(server.URL, secret)
	if _, err := notifications.BotWriter(server.URL, "invalid")(t.Context(), notifications.Notice{Kind: "available", Count: 1}); err == nil {
		t.Fatal("unsigned draft accepted")
	}
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/internal/notification-voice", strings.NewReader(`{"kind":"available","count":1,"privateTitle":"titre privé"}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 || generations != 0 {
		t.Fatal("unapproved notice metadata reached writer")
	}
	d := notifications.NewDiscord("fixture", writer)
	var delivered string
	checked := false
	d.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/users/@me/channels") {
			return botResponse(200, `{"id":"456","type":1,"recipients":[{"id":"123"}]}`), nil
		}
		if !checked {
			t.Fatal("permission check ran before the draft or after the send")
		}
		var body struct{ Content string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		delivered = body.Content
		return botResponse(200, `{"id":"789","channel_id":"456"}`), nil
	})
	item := notifications.Message{Title: "titre privé", URL: "https://plex-secret.test/film"}
	err = d.SendValidated(context.Background(), "123", "notice", []notifications.Message{item}, "available", func() error { checked = generations == 1; return nil })
	if err != nil || !strings.HasPrefix(delivered, modelReply) || !strings.Contains(delivered, item.Title) || !strings.Contains(delivered, item.URL) {
		t.Fatal(delivered, err)
	}
	b.Eris.HTTP.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return botResponse(503, "{}"), nil })
	delivered = ""
	err = d.SendValidated(context.Background(), "123", "retry", []notifications.Message{item}, "available", nil)
	if err == nil || delivered != "" {
		t.Fatal("a canned message escaped while the model was down")
	}
}

func TestRemovalDraftNeverReceivesAnAudienceSize(t *testing.T) {
	secret := strings.Repeat("x", 32)
	b := NewBot(config.Config{BotAPISecret: secret, ErisAPIURL: "http://model.test"})
	server := httptest.NewServer(b.Handler())
	defer server.Close()
	writer := notifications.BotWriter(server.URL, secret)
	for _, sample := range []struct {
		text  string
		valid bool
	}{
		{"Le retrait est estimé ; une personne est concernée.", false},
		{"Il quitte le catalogue et 3 abonnés le suivent.", false},
		{"si vous vouliez le voir, gardez un œil sur la date juste en dessous 👀", true},
	} {
		b.Eris.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			var req struct{ Messages []eris.Message }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			var input struct{ Result map[string]any }
			if err := json.Unmarshal([]byte(req.Messages[len(req.Messages)-1].Content), &input); err != nil {
				t.Fatal(err)
			}
			if len(input.Result) != 1 || input.Result["départ_du_catalogue"] == nil {
				t.Fatalf("unexpected drafting facts: %v", input.Result)
			}
			draft, _ := json.Marshal(map[string]string{"text": sample.text})
			packet, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": eris.Message{Role: "assistant", Content: string(draft)}}}})
			return botResponse(200, string(packet)), nil
		})
		got, err := writer(t.Context(), notifications.Notice{Kind: "channel_removal", Count: 1})
		if sample.valid && (err != nil || got != sample.text) || !sample.valid && (err == nil || got != "") {
			t.Errorf("%q: got %q, err=%v", sample.text, got, err)
		}
	}
}
