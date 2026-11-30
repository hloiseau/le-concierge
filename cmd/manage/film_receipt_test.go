package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/hloiseau/le-concierge/internal/store"
)

func TestDelegatedFilmCommandUsesHistoricalReceiptAndNeverReservesOne(t *testing.T) {
	const from = "2025-02-12T13:00:00Z"
	const until = "2025-02-12T13:00:10Z"
	for _, mode := range []string{"matches", "different", "missing", "unconfirmed", "another member", "account changed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "existing.db")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			member, err := db.LoginPlex(ctx, "77777", "Fixture")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.LinkDiscord(ctx, member.ID, "77777", "22222"); err != nil {
				t.Fatal(err)
			}
			receiptReads, lookups := 0, 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("X-Api-Key") != "fixture" {
					t.Error("unexpected request", r.Method, r.URL)
				}
				switch r.URL.Path {
				case "/api/v1/user":
					lookups++
					id := 3
					if mode == "account changed" && lookups == 2 {
						id = 4
					}
					fmt.Fprintf(w, `{"pageInfo":{"results":1},"results":[{"id":%d,"plexId":77777}]}`, id)
				case "/api/v1/auth/me":
					if r.Header.Get("X-Api-User") != "3" {
						t.Error("wrong beneficiary")
					}
					fmt.Fprint(w, `{"id":3}`)
				case "/api/v1/request/17":
					receiptReads++
					id := 3
					if mode == "different" {
						id = 4
					}
					fmt.Fprintf(w, `{"id":17,"type":"movie","is4k":false,"media":{"tmdbId":12},"requestedBy":{"id":%d,"displayName":"private-name"},"createdAt":"2025-02-12T13:00:08.015Z"}`, id)
				default:
					t.Error("unexpected path", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer api.Close()
			owner := member.ID
			if mode == "another member" {
				owner = "other-fixture"
			}
			// Format used by submitErisRequest before the receipt checker existed.
			legacyKey := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q:%q:3:movie:12:[]:standard", api.URL, owner))))
			id := 17
			if mode == "unconfirmed" {
				id = 0
			}
			rowsBefore := 0
			if mode != "missing" {
				_, err = db.DB.Exec("INSERT INTO eris_seerr_attempts(action_key,request_id) VALUES(?,?)", legacyKey, id)
				if err != nil {
					t.Fatal(err)
				}
				rowsBefore = 1
			}
			t.Setenv("APP_ENV", "development")
			t.Setenv("ERIS_MEDIA_REQUEST_DELEGATION", "11111:22222")
			t.Setenv("SEERR_URL", api.URL)
			t.Setenv("SEERR_API_KEY", "fixture")
			var out bytes.Buffer
			err = runDelegatedFilmCheck([]string{"--database", path, "--tmdb-id", "12", "--from", from, "--until", until}, &out)
			switch mode {
			case "matches", "different":
				if err != nil || out.String() != fmt.Sprintf("{\"requestId\":17,\"matchesBeneficiary\":%t}\n", mode == "matches") || receiptReads != 1 {
					t.Fatal(out.String(), err, receiptReads)
				}
			default:
				if out.Len() != 0 || err == nil || (receiptReads == 1) != (mode == "account changed") {
					t.Fatal("uncertain check disclosed a verdict", out.String(), err, receiptReads)
				}
			}
			var rows int
			if err := db.DB.QueryRow("SELECT count(*) FROM eris_seerr_attempts").Scan(&rows); err != nil || rows != rowsBefore {
				t.Fatal(rows, err)
			}
			if rowsBefore == 1 {
				got, err := db.SeerrReceipt(ctx, legacyKey)
				if err != nil || got != int64(id) {
					t.Fatal("check modified the receipt", got, err)
				}
			}
		})
	}
}
