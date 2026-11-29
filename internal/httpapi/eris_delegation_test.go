package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/eris"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

func TestErisDelegatesMediaToTheActualRecipient(t *testing.T) {
	for _, tc := range []struct {
		name, action, wantStatus string
		admin                    bool
		gateway                  bool
		adminIsDelegate          bool
	}{
		{name: "administrator creates", action: "request", wantStatus: "created", admin: true},
		{name: "configured administrator keeps normal creation rights", action: "request", wantStatus: "created", admin: true, adminIsDelegate: true},
		{name: "administrator reads", action: "status", admin: true},
		{name: "delegate creates", action: "request", wantStatus: "created"},
		{name: "gateway delegate creates without Hub account", action: "request", wantStatus: "created", gateway: true},
		{name: "configured administrator without Hub can use the delegation", action: "request", wantStatus: "created", adminIsDelegate: true},
		{name: "delegate gets mismatched receipt", action: "request", wantStatus: "outcome_unknown_do_not_retry"},
		{name: "Seerr denies beneficiary", action: "request", wantStatus: "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			seed(t, s, "22222", true)
			if tc.admin {
				seed(t, s, "11111", true)
				s.Config.AdminIDs = []string{"11111"}
				s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "33333", OwnerDiscordID: "22222"}
				if tc.adminIsDelegate {
					s.Config.ErisMediaRequestDelegation.ActorDiscordID = "11111"
					delete(s.grants, "22222")
				}
			} else {
				s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
				if tc.adminIsDelegate {
					s.Config.AdminIDs = []string{"11111"}
				}
			}
			s.Config.BotAPISecret = strings.Repeat("s", 32)
			posts, reads, searches := 0, 0, 0
			s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v10/channels/33333":
					return response(200, `{"id":"33333","guild_id":"23456"}`), nil
				case "/api/v10/channels/33333/messages/99999":
					return response(200, fmt.Sprintf(`{"id":"99999","channel_id":"33333","timestamp":%q,"content":"<@12345> Demande le film Horizon (2010) pour <@22222>","author":{"id":"11111","username":"delegate"},"mentions":[{"id":"12345"},{"id":"22222"}]}`, time.Now().Format(time.RFC3339))), nil
				case "/api/v1/user":
					return response(200, `{"pageInfo":{"results":2},"results":[{"id":2,"plexId":11111},{"id":3,"plexId":22222}]}`), nil
				case "/api/v1/auth/me":
					return response(200, `{"id":3}`), nil
				case "/api/v1/search":
					searches++
					if r.Header.Get("X-Api-User") != "3" || r.URL.Query().Get("query") != "Horizon" {
						t.Fatal("title lookup was not scoped to the beneficiary and requested title")
					}
					return response(200, `{"results":[{"id":270946,"mediaType":"movie","title":"Horizon","releaseDate":"2010-01-01"}]}`), nil
				case "/api/v1/movie/270946":
					return response(200, `{"id":270946,"title":"Horizon"}`), nil
				case "/api/v1/user/3/requests":
					reads++
					return response(200, `{"pageInfo":{"results":1},"results":[{"id":415,"type":"movie","status":2,"requestedBy":{"id":3},"media":{"tmdbId":270946}}]}`), nil
				case "/api/v1/request":
					posts++
					if r.Method != http.MethodPost || r.Header.Get("X-Api-User") != "3" {
						t.Error("request not submitted as its beneficiary")
					}
					switch tc.wantStatus {
					case "denied":
						return response(http.StatusForbidden, `{}`), nil
					case "outcome_unknown_do_not_retry":
						return response(201, `{"id":415,"type":"movie","requestedBy":{"id":2},"media":{"tmdbId":270946}}`), nil
					}
					return response(201, `{"id":415,"type":"movie","requestedBy":{"id":3},"media":{"tmdbId":270946}}`), nil
				default:
					t.Error("unexpected route", r.URL.Path)
					return response(500, `{}`), nil
				}
			})
			p := eris.Plan{Action: tc.action, TargetDiscordID: "22222"}
			if !tc.admin {
				p.Query, p.Year, p.Kind = "Horizon", 2010, "movie"
			} else if tc.action == "request" {
				p.MediaID, p.Kind = 270946, "movie"
			}
			body := strings.Replace(erisSlash, "Arrival", "Demande le film Horizon (2010) pour <@22222>", 1)
			in := signedErisTool(t, s, p, body)
			if tc.gateway {
				s.Config.DiscordBotToken = "fixture"
				in = eris.ToolRequest{Plan: p, ChannelID: "33333", MessageID: "99999"}
			}
			w := callErisTool(s, in)
			if w.Code != 200 || tc.action == "request" && (posts != 1 || reads != 0) || tc.action == "status" && (reads != 1 || posts != 0) {
				t.Fatalf("delegated %s failed: http=%d posts=%d reads=%d body=%s", tc.action, w.Code, posts, reads, w.Body)
			}
			var reply eris.ToolReply
			if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
				t.Fatal("invalid tool envelope", w.Body)
			}
			var facts struct {
				RequestOwner struct {
					DiscordID string `json:"discordId"`
				} `json:"requestOwner"`
				ActedBy struct {
					DiscordID string `json:"discordId"`
				} `json:"actedBy"`
				Delegated bool   `json:"delegated"`
				Verified  bool   `json:"requestOwnerVerified"`
				Status    string `json:"status"`
			}
			if json.Unmarshal([]byte(reply.Content), &facts) != nil || facts.RequestOwner.DiscordID != "22222" || facts.ActedBy.DiscordID != "11111" || !facts.Delegated {
				t.Fatal("missing or incorrect author and beneficiary", reply.Content)
			}
			wantVerified := tc.action == "status" || tc.wantStatus == "created"
			if facts.Verified != wantVerified || facts.Status != tc.wantStatus {
				t.Fatal("receipt or ownership verification disagrees with Seerr", reply.Content)
			}
			if !tc.admin {
				if searches != 1 {
					t.Fatal("delegated title not resolved in the creation")
				}
				if _, err := s.Store.UserByDiscord(context.Background(), "11111"); err == nil {
					t.Fatal("delegated creation provisioned a Hub account for the actor")
				}
			}
		})
	}
}

func TestErisMediaRequestDelegationScope(t *testing.T) {
	for _, tc := range []struct{ action, actor, owner string }{
		{"status", "11111", "22222"},
		{"request", "11111", "33333"},
		{"request", "33333", "22222"},
		{"request", "22222", "11111"},
	} {
		t.Run(tc.action+"/"+tc.actor+"/"+tc.owner, func(t *testing.T) {
			s := fixture(t)
			for _, id := range []string{"11111", "22222", "33333"} {
				seed(t, s, id, true)
			}
			s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
			s.Config.BotAPISecret = strings.Repeat("s", 32)
			s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				t.Fatal("delegation outside its scope reached an upstream service", r.URL.Path)
				return nil, nil
			})
			p := eris.Plan{Action: tc.action, TargetDiscordID: tc.owner}
			if tc.action == "request" {
				p.MediaID, p.Kind = 270946, "movie"
			}
			body := strings.NewReplacer("11111", tc.actor, "Arrival", "Pour <@"+tc.owner+">").Replace(erisSlash)
			w := callErisTool(s, signedErisTool(t, s, p, body))
			if w.Code != 200 || !strings.Contains(w.Body.String(), "admin_required_for_other_member") {
				t.Fatal("expected delegation denial", w.Code, w.Body)
			}
		})
	}
}

func TestErisMediaRequestDelegationKeepsPersonalRequests(t *testing.T) {
	s := fixture(t)
	s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
	for _, id := range []string{"11111", "22222"} {
		seed(t, s, id, true)
		ctx := context.Background()
		actor, err := s.Store.UserByDiscord(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{"self", id} {
			owner, code := s.erisRequestOwner(ctx, actor, target)
			if code != "" || owner.ID != actor.ID {
				t.Fatal("a personal request changed owner", code)
			}
		}
	}
}

func TestErisMediaRequestDelegationWithoutHubStaysNarrow(t *testing.T) {
	const owner = "22222"
	request := eris.Plan{Action: "request", TargetDiscordID: owner, Kind: "movie", Query: "Horizon"}
	for _, tc := range []struct {
		name, message, want string
		plan                eris.Plan
	}{
		{"personal", "Demande ce film", "hub_access_required", eris.Plan{Action: "request", TargetDiscordID: "self", Kind: "movie", MediaID: 42}},
		{"other recipient", "Demande Horizon pour <@33333>", "hub_access_required", eris.Plan{Action: "request", TargetDiscordID: "33333", Kind: "movie", Query: "Horizon"}},
		{"catalogue", "Cherche Horizon pour <@22222>", "hub_access_required", eris.Plan{Action: "lookup", Query: "Horizon"}},
		{"request list", "Les demandes de <@22222>", "hub_access_required", eris.Plan{Action: "status", TargetDiscordID: owner}},
		{"other Hub tool", "Les nouveautés pour <@22222>", "hub_access_required", eris.Plan{Action: "recent"}},
		{"missing mention", "Demande Horizon", "mention_beneficiary_to_delegate_not_sent", request},
		{"unlinked beneficiary", "Demande Horizon pour <@22222>", "target_member_not_linked_not_sent", request},
		{"inactive beneficiary", "Demande Horizon pour <@22222>", "beneficiary_access_required_not_sent", request},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: owner}
			s.Config.BotAPISecret = strings.Repeat("s", 32)
			if tc.name != "unlinked beneficiary" {
				seed(t, s, owner, true)
			}
			if tc.name == "inactive beneficiary" {
				delete(s.grants, owner)
			}
			s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				t.Fatal("out-of-scope call reached upstream", r.URL.Path)
				return nil, nil
			})
			body := strings.Replace(erisSlash, "Arrival", tc.message, 1)
			w := callErisTool(s, signedErisTool(t, s, tc.plan, body))
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatal("unexpected result", w.Code, w.Body)
			}
		})
	}
}

func TestErisDelegationNeverFallsBackToTheCallerOrExposesRevokedData(t *testing.T) {
	for _, action := range []string{"request", "status"} {
		for _, state := range []string{"not admin", "unknown recipient", "recipient unlinked", "actor revoked", "admin revoked", "pair revoked", "recipient removed"} {
			t.Run(action+"/"+state, func(t *testing.T) {
				s := fixture(t)
				seed(t, s, "11111", true)
				seed(t, s, "22222", true)
				s.Config.AdminIDs = []string{"11111"}
				s.Config.BotAPISecret = strings.Repeat("s", 32)
				if state == "not admin" {
					s.Config.AdminIDs = nil
				}
				if state == "pair revoked" {
					s.Config.AdminIDs = nil
					s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
				}
				if state == "recipient unlinked" {
					s.Store.Delete(context.Background(), "22222")
				}
				reads, posts := 0, 0
				revoke := func() {
					switch state {
					case "actor revoked":
						s.mu.Lock()
						delete(s.grants, "11111")
						s.mu.Unlock()
					case "admin revoked":
						s.Config.AdminIDs = nil
					case "pair revoked":
						s.Config.ErisMediaRequestDelegation = nil
					case "recipient removed":
						s.Store.Delete(context.Background(), "22222")
					}
				}
				s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
					reads++
					switch r.URL.Path {
					case "/api/v1/user":
						return response(200, `{"pageInfo":{"results":2},"results":[{"id":2,"plexId":11111},{"id":3,"plexId":22222}]}`), nil
					case "/api/v1/auth/me":
						return response(200, `{"id":3}`), nil
					case "/api/v1/movie/270946":
						revoke()
						return response(200, `{"id":270946,"title":"HIDDEN_RESULT"}`), nil
					case "/api/v1/user/3/requests":
						revoke()
						return response(200, `{"pageInfo":{"results":1},"results":[{"id":415,"type":"movie","requestedBy":{"id":3},"media":{"tmdbId":270946}}]}`), nil
					case "/api/v1/request":
						posts++
						return response(500, `{}`), nil
					default:
						t.Error("wrong identity or endpoint", r.URL.Path)
						return response(500, `{}`), nil
					}
				})
				p := eris.Plan{Action: action, TargetDiscordID: "22222"}
				if action == "request" {
					p.MediaID, p.Kind = 270946, "movie"
				}
				if state == "unknown recipient" {
					p.TargetDiscordID = "77777"
				}
				body := strings.Replace(erisSlash, "Arrival", "Demande le film pour <@22222>", 1)
				w := callErisTool(s, signedErisTool(t, s, p, body))
				if w.Code != 200 || posts != 0 || strings.Contains(w.Body.String(), "HIDDEN_RESULT") {
					t.Fatal(state, w.Code, w.Body, posts)
				}
				if (state == "not admin" || state == "unknown recipient" || state == "recipient unlinked") && reads != 0 {
					t.Fatal("read before delegation was authorized", reads)
				}
				if state == "pair revoked" && action == "request" && s.Config.ErisMediaRequestDelegation != nil {
					t.Fatal("test did not reach revocation before submission")
				}
			})
		}
	}
}

func TestConfirmedRequestReceiptCannotClaimAnOwnerAfterReassignment(t *testing.T) {
	s := fixture(t)
	posts, checks := 0, 0
	s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/auth/me":
			return response(200, `{"id":2}`), nil
		case "/api/v1/request":
			posts++
			return response(201, `{"id":415,"type":"movie","requestedBy":{"id":2},"media":{"tmdbId":270946}}`), nil
		case "/api/v1/request/415":
			checks++
			return response(200, `{"id":415,"type":"movie","requestedBy":{"id":3},"media":{"tmdbId":270946}}`), nil
		default:
			t.Error(r.URL.Path)
			return response(500, `{}`), nil
		}
	})
	p := erisMediaRequest{UserID: "11111", SeerrID: 2, Candidate: upstream.RequestCandidate{ID: 270946, Kind: "movie", Title: "Les Pingouins de Madagascar"}}
	first := s.submitErisRequest(context.Background(), p)
	second := s.submitErisRequest(context.Background(), p)
	if !strings.Contains(first.Content, `"status":"created"`) || !strings.Contains(second.Content, "stored_request_owner_unverified") || posts != 1 || checks != 1 {
		t.Fatal(first, second, posts, checks)
	}
}

func TestErisSignedInteractionPreservesWhitespaceAndMentionBytes(t *testing.T) {
	s := fixture(t)
	s.Config.BotAPISecret = strings.Repeat("s", 32)
	var pretty bytes.Buffer
	json.Indent(&pretty, []byte(strings.Replace(erisSlash, "Arrival", "<@22222> & films", 1)), "", "  ")
	in := signedErisTool(t, s, eris.Plan{Action: "monitoring"}, pretty.String())
	w := callErisTool(s, in)
	if w.Code != 200 {
		t.Fatal("signed interaction bytes were rewritten in transit", w.Body)
	}
}
