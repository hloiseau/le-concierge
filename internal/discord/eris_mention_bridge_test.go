package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestMentionAfterAReportKeepsTheOriginalMemberAndDiagnosis(t *testing.T) {
	for _, mode := range []string{"cached", "fetched", "different author", "old report", "foreign channel", "no history", "private nonmember"} {
		t.Run(mode, func(t *testing.T) {
			b, _ := signedCommand(t, "eris")
			b.Eris.V2, b.Config.DiscordMessageContent = true, true
			event := mentionFixture().Message
			event.Timestamp = time.Now().UTC()
			ch := &discordgo.Channel{ID: event.ChannelID, GuildID: event.GuildID}
			parent := &discordgo.Channel{ID: "55555", GuildID: event.GuildID}
			if mode == "private nonmember" {
				ch.ParentID, ch.Type = parent.ID, discordgo.ChannelTypeGuildPrivateThread
			}
			perm := int64(discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory)
			if mode == "no history" {
				perm = discordgo.PermissionViewChannel
			}
			s, _ := discordgo.New("Bot fixture")
			if err := s.State.GuildAdd(&discordgo.Guild{ID: event.GuildID, Channels: []*discordgo.Channel{ch, parent}, Members: []*discordgo.Member{{User: event.Author}}, Roles: []*discordgo.Role{{ID: event.GuildID, Permissions: perm}}}); err != nil {
				t.Fatal(err)
			}
			message := func(id, author, body string, age time.Duration) *discordgo.Message {
				return &discordgo.Message{ID: id, ChannelID: ch.ID, Author: &discordgo.User{ID: author, Bot: author == b.Config.DiscordClientID}, Content: body, Timestamp: event.Timestamp.Add(-age)}
			}
			link := func(from, to *discordgo.Message) {
				from.Type = discordgo.MessageTypeReply
				from.MessageReference = &discordgo.MessageReference{MessageID: to.ID, ChannelID: ch.ID, GuildID: ch.GuildID}
			}
			original := message("80001", "22222", "Mon film attend un import.", 44*time.Minute)
			diagnosis := message("80002", b.Config.DiscordClientID, "Le fichier de la demande est en attente d’identification.", 43*time.Minute)
			report := message("80003", event.Author.ID, "J’ai traité cet import.", 42*time.Second)
			link(diagnosis, original)
			link(report, diagnosis)
			switch mode {
			case "different author":
				report.Author.ID = "44444"
			case "old report":
				report.Timestamp = event.Timestamp.Add(-4 * time.Minute)
			case "foreign channel":
				report.MessageReference.ChannelID = parent.ID
			}
			history, lookups := 0, 0
			s.Client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				var data any
				switch {
				case strings.HasSuffix(r.URL.Path, "/channels/"+ch.ID):
					data = ch
				case strings.Contains(r.URL.Path, "/thread-members/"):
					return botResponse(404, "{}"), nil
				case strings.HasSuffix(r.URL.Path, "/messages"):
					history++
					if r.URL.Query().Get("before") != event.ID || r.URL.Query().Get("limit") != "6" {
						t.Error(r.URL)
					}
					if mode == "fetched" {
						data = []*discordgo.Message{report}
					} else {
						data = []*discordgo.Message{report, diagnosis, original}
					}
				case strings.HasSuffix(r.URL.Path, "/messages/"+diagnosis.ID):
					lookups++
					data = diagnosis
				case strings.HasSuffix(r.URL.Path, "/messages/"+original.ID):
					lookups++
					data = original
				default:
					t.Error(r.URL)
					return botResponse(404, "{}"), nil
				}
				raw, _ := json.Marshal(data)
				return botResponse(200, string(raw)), nil
			})}
			in := b.erisDiscordInput(context.Background(), s, event)
			got := in.ReplyContext
			if in.Speaker.ID != event.Author.ID {
				t.Fatalf("speaker %s", in.Speaker.ID)
			}
			switch mode {
			case "cached", "fetched":
				if len(got) != 3 || got[0].Author.ID != original.Author.ID || !got[1].ByEris || got[2].Author.ID != event.Author.ID || got[2].ReplyTo != diagnosis.ID || got[1].ReplyTo != original.ID || got[0].Quoted || got[1].Quoted || got[1].Text != diagnosis.Content {
					t.Fatalf("wrong context %+v", got)
				}
			case "no history", "private nonmember":
				if history != 0 || len(got) != 0 {
					t.Fatalf("leaked history %+v", got)
				}
			default:
				if len(got) != 1 || got[0].MessageID != report.ID {
					t.Fatalf("unexpected bridge %+v", got)
				}
			}
			if mode == "fetched" && lookups != 2 || mode != "fetched" && lookups != 0 {
				t.Fatal("unexpected lookup count", lookups)
			}
		})
	}
}
