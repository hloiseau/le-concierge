package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/eris"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

func TestErisDelegatesMediaToTheActualRecipient(t *testing.T) {
	for _, tc := range []struct {
		name, action, wantStatus string
		admin                    bool
	}{
		{name: "administrator creates", action: "request", wantStatus: "created", admin: true},
		{name: "administrator reads", action: "status", admin: true},
		{name: "delegate creates", action: "request", wantStatus: "created"},
		{name: "delegate gets mismatched receipt", action: "request", wantStatus: "outcome_unknown_do_not_retry"},
		{name: "Seerr denies beneficiary", action: "request", wantStatus: "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			seed(t, s, "11111", true)
			seed(t, s, "22222", true)
			if tc.admin {
				s.Config.AdminIDs = []string{"11111"}
				s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "33333", OwnerDiscordID: "22222"}
			} else {
				s.Config.ErisMediaRequestDelegation = &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
			}
			s.Config.BotAPISecret = strings.Repeat("s", 32)
			posts, reads := 0, 0
			s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v1/user":
					return response(200, `{"pageInfo":{"results":2},"results":[{"id":2,"plexId":11111},{"id":3,"plexId":22222}]}`), nil
				case "/api/v1/auth/me":
					return response(200, `{"id":3}`), nil
				case "/api/v1/movie/270946":
					return response(200, `{"id":270946,"title":"Les Pingouins de Madagascar"}`), nil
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
			if tc.action == "request" {
				p.MediaID, p.Kind = 270946, "movie"
			}
			body := strings.Replace(erisSlash, "Arrival", "Demande les Pingouins pour <@22222>", 1)
			w := callErisTool(s, signedErisTool(t, s, p, body))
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
			owner, code := s.erisRequestOwner(ctx, actor, eris.Plan{Action: "request", TargetDiscordID: target})
			if code != "" || owner.ID != actor.ID {
				t.Fatal("a personal request changed owner", code)
			}
		}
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
				w := callErisTool(s, signedErisTool(t, s, p, erisSlash))
				if w.Code != 200 || posts != 0 || strings.Contains(w.Body.String(), "HIDDEN_RESULT") {
					t.Fatal(state, w.Code, w.Body, posts)
				}
				if (state == "not admin" || state == "unknown recipient" || state == "recipient unlinked") && reads != 0 {
					t.Fatal("read before delegation was authorized", reads)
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
