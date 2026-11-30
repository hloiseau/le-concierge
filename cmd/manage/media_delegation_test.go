package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/store"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

func TestMediaDelegationCheckIsReadOnlyAndVerifiesTheEffectiveSeerrOwner(t *testing.T) {
	ctx := context.Background()
	dbpath := filepath.Join(t.TempDir(), "accounts.db")
	db, err := store.Open(dbpath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	owner, err := db.Upsert(ctx, "22222", "Beneficiary")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.LinkPlex(ctx, owner.ID, "77777"); err != nil {
		t.Fatal(err)
	}
	for _, actual := range []int{3, 2} {
		t.Run(fmt.Sprint(actual), func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("production check attempted a write")
				}
				switch r.URL.Path {
				case "/api/v1/user":
					fmt.Fprint(w, `{"pageInfo":{"results":1},"results":[{"id":3,"plexId":77777}]}`)
				case "/api/v1/auth/me":
					if r.Header.Get("X-Api-User") != "3" {
						t.Error("wrong effective identity")
					}
					fmt.Fprintf(w, `{"id":%d}`, actual)
				default:
					t.Error("unexpected upstream endpoint", r.URL.Path)
				}
			}))
			defer api.Close()
			c := config.Config{DatabasePath: dbpath, SeerrURL: api.URL, SeerrAPIKey: "test",
				ErisMediaRequestDelegation: &config.MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}}
			var out bytes.Buffer
			err := checkMediaDelegation(ctx, c, upstream.New(), nil, &out)
			if actual != 3 {
				if err == nil || out.Len() != 0 {
					t.Fatal("confirmed the wrong identity", out.String())
				}
				return
			}
			var receipt map[string]bool
			if err != nil || json.Unmarshal(out.Bytes(), &receipt) != nil || len(receipt) != 2 ||
				!receipt["beneficiarySeerrIdentityVerified"] || receipt["actorAlreadyAdmin"] {
				t.Fatal("invalid read-only verification receipt", out.String(), err)
			}
		})
	}
}
