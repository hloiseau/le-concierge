package discord

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/hloiseau/le-concierge/internal/discordchannels"
	"github.com/hloiseau/le-concierge/internal/eris"
)

const timeoutInstruction = "Mets <@22222> en sourdine pendant 10 minutes"

func TestTimeoutFromSignedInteractionAndGateway(t *testing.T) {
	for _, entry := range []string{"slash", "mention"} {
		t.Run(entry, func(t *testing.T) {
			body := strings.Replace(interestSlash, `"name":"salons"`, `"name":"eris","options":[{"name":"message","type":3,"value":"`+timeoutInstruction+`"}]`, 1)
			b, req, webhooks := signedInterest(t, body)
			b.Config.DiscordInterests, b.Config.DiscordInterestsChannelID = nil, ""
			var deadline *time.Time
			reads, writes := 0, 0
			b.Client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v10/users/@me":
					return botResponse(200, `{"id":"12345","bot":true}`), nil
				case "GET /api/v10/guilds/23456":
					return botResponse(200, `{"id":"23456","owner_id":"99998","roles":[{"id":"23456","permissions":"1024","position":0,"managed":false},{"id":"34568","permissions":"1099511627776","position":2,"managed":false}]}`), nil
				case "GET /api/v10/guilds/23456/members/12345":
					return botResponse(200, `{"user":{"id":"12345","bot":true},"roles":["34568"]}`), nil
				case "GET /api/v10/guilds/23456/members/11111":
					return botResponse(200, `{"user":{"id":"11111"},"roles":["34568"]}`), nil
				case "GET /api/v10/guilds/23456/members/22222":
					reads++
					wire, _ := json.Marshal(deadline)
					return botResponse(200, `{"user":{"id":"22222"},"roles":[],"communication_disabled_until":`+string(wire)+`}`), nil
				case "PATCH /api/v10/guilds/23456/members/22222":
					writes++
					var update struct {
						Until *time.Time `json:"communication_disabled_until"`
					}
					if err := json.NewDecoder(r.Body).Decode(&update); err != nil || update.Until == nil || r.Header.Get("X-Audit-Log-Reason") != "eris-timeout-11111" {
						t.Error("missing deadline or authenticated requester", err)
					}
					deadline = update.Until
					return botResponse(200, `{}`), nil
				default:
					return webhooks.roundTrip(r)
				}
			})
			var reply string
			if entry == "slash" {
				w := httptest.NewRecorder()
				b.Handler().ServeHTTP(w, req)
				b.Wait()
				if w.Code != 202 || len(webhooks.replies) != 1 {
					t.Fatal(w.Code, webhooks.replies)
				}
				reply = webhooks.replies[0].Content
			} else {
				s, _ := discordgo.New("Bot fixture")
				s.Client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/typing") {
						return botResponse(204, ""), nil
					}
					var msg discordgo.MessageSend
					if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.AllowedMentions == nil || len(msg.AllowedMentions.Parse) != 0 || len(msg.AllowedMentions.Users) != 0 {
						t.Error("unexpected gateway reply or mentions")
					}
					reply = msg.Content
					return botResponse(200, `{"id":"99997"}`), nil
				})}
				m := mentionFixture()
				m.Content = "<@12345> " + timeoutInstruction
				m.Mentions = append(m.Mentions, &discordgo.User{ID: "22222"})
				b.handleMention(t.Context(), s, m)
				b.Wait()
			}
			if reads != 2 || writes != 1 || deadline == nil || !strings.Contains(reply, fmt.Sprintf("<t:%d:F>", deadline.Unix())) || !strings.Contains(reply, "<@22222>") {
				t.Fatal(reads, writes, deadline, reply)
			}
		})
	}
}

func TestTimeoutCannotOriginateFromConversationContext(t *testing.T) {
	b, _ := signedCommand(t, "eris")
	b.Client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected Discord API request %s %s", r.Method, r.URL.Path)
		return botResponse(503, `{}`), nil
	})
	public := "23456:11111:33333"
	direct := eris.ToolRequest{MessageID: "99999", ChannelID: "33333"}
	for _, tc := range []struct {
		owner, message, reference string
		proof                     eris.ToolRequest
	}{
		{public, "Qu’en penses-tu ?", timeoutInstruction, direct},
		{public, timeoutInstruction, "", eris.ToolRequest{MessageID: "99999", ContextMessageID: "88888", ChannelID: "33333"}},
		{public, timeoutInstruction, "", eris.ToolRequest{}},
		{"34567:11111:33333", timeoutInstruction, "", direct},
	} {
		b.erisDiscordReply(t.Context(), tc.owner, tc.message, false, tc.proof, tc.reference, eris.DiscordInput{VisualNote: timeoutInstruction})
	}
}

func TestConcurrentTimeoutRequestsForSameMember(t *testing.T) {
	b, _ := signedCommand(t, "eris")
	b.Config.DiscordBotToken = "fixture"
	started, release := make(chan struct{}), make(chan struct{})
	b.Client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		close(started)
		<-release
		return botResponse(403, `{}`), nil
	})
	r := discordchannels.TimeoutRequest{Target: "22222", Duration: time.Minute}
	finished := make(chan string, 1)
	go func() { finished <- b.timeoutMember(t.Context(), "11111", r) }()
	<-started
	second := b.timeoutMember(t.Context(), "44444", r)
	close(release)
	if first := <-finished; !strings.Contains(second, "déjà en cours") || !strings.Contains(first, "403") {
		t.Fatal(first, second)
	}
}
