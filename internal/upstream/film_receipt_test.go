package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCompareFilmReceiptReadsOneVerifiedRequest(t *testing.T) {
	from := time.Date(2025, 2, 12, 13, 0, 0, 0, time.UTC)
	until := from.Add(10 * time.Second)
	for _, tc := range []string{"owner", "different owner", "missing owner", "wrong film", "wrong request", "series", "4k", "unknown edition", "seasons", "before", "upper bound", "no date", "deleted", "denied"} {
		t.Run(tc, func(t *testing.T) {
			reads := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.Method != "GET" || r.URL.Path != "/api/v1/request/17" || r.URL.RawQuery != "" || r.Header.Get("X-Api-Key") != "fixture" || r.Header.Get("X-Api-User") != "" {
					t.Errorf("unexpected receipt read %s %s", r.Method, r.URL)
				}
				item := map[string]any{"id": 17, "type": "movie", "media": map[string]int{"tmdbId": 12}, "requestedBy": map[string]int{"id": 3}, "is4k": false, "createdAt": from.Format(time.RFC3339Nano)}
				switch tc {
				case "different owner":
					item["requestedBy"] = map[string]int{"id": 4}
				case "missing owner":
					delete(item, "requestedBy")
				case "wrong film":
					item["media"] = map[string]int{"tmdbId": 13}
				case "wrong request":
					item["id"] = 18
				case "series":
					item["type"] = "tv"
				case "4k":
					item["is4k"] = true
				case "unknown edition":
					delete(item, "is4k")
				case "seasons":
					item["seasons"] = []map[string]int{{"seasonNumber": 1}}
				case "before":
					item["createdAt"] = from.Add(-time.Nanosecond).Format(time.RFC3339Nano)
				case "upper bound":
					item["createdAt"] = until.Format(time.RFC3339Nano)
				case "no date":
					delete(item, "createdAt")
				case "deleted":
					w.WriteHeader(404)
					return
				case "denied":
					w.WriteHeader(403)
					return
				}
				_ = json.NewEncoder(w).Encode(item)
			}))
			defer s.Close()
			match, err := New().CompareFilmReceipt(context.Background(), s.URL, "fixture", 17, 3, 12, from, until)
			if reads != 1 || match != (tc == "owner") {
				t.Fatal("incorrect owner comparison", reads, match, err)
			}
			switch tc {
			case "owner", "different owner":
				if err != nil {
					t.Fatal(err)
				}
			case "deleted":
				if !errors.Is(err, ErrNotFound) {
					t.Fatal(err)
				}
			case "denied":
				if !errors.Is(err, ErrDenied) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, ErrIncomplete) {
					t.Fatal("invalid receipt yielded a verdict", err)
				}
			}
		})
	}
}
