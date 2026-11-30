package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestFrenchAndOriginalPersonalTitles(t *testing.T) {
	for _, tc := range []struct {
		query string
		count int
		other bool
	}{
		{"Les etoile", 2, false}, {"Northern Lights", 1, false}, {"Luci", 1, false}, {"missing", 0, false}, {"Northern Lights", 0, true},
	} {
		t.Run(tc.query+strconv.FormatBool(tc.other), func(t *testing.T) {
			otherDetail := false
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("title lookup wrote to service")
				}
				var data any
				switch r.URL.Path {
				case "/api/v1/user/3/requests":
					owner := 3
					if tc.other {
						owner = 4
					}
					data = map[string]any{"pageInfo": map[string]int{"results": 2}, "results": []any{
						map[string]any{"id": 1, "type": "movie", "requestedBy": map[string]int{"id": 3}, "media": map[string]int{"tmdbId": 12}},
						map[string]any{"id": 2, "type": "tv", "requestedBy": map[string]int{"id": owner}, "media": map[string]int{"tmdbId": 13}},
					}}
				case "/api/v1/movie/12":
					if r.URL.Query().Get("language") == "fr-FR" {
						data = map[string]any{"id": 12, "title": "Les Étoiles", "originalTitle": "Northern Lights"}
					} else {
						data = map[string]any{"title": "Luci del nord"}
					}
				case "/api/v1/tv/13":
					otherDetail = true
					data = map[string]any{"id": 13, "name": "Les Étoiles", "originalName": "The Constellations"}
				default:
					t.Error("outside personal catalog", r.URL)
					w.WriteHeader(404)
					return
				}
				_ = json.NewEncoder(w).Encode(data)
			}))
			defer s.Close()
			items, err := New().FindPersonalRequests(context.Background(), s.URL, "key", 3, tc.query)
			if tc.other {
				if !errors.Is(err, ErrDenied) || otherDetail || len(items) != 0 {
					t.Fatal("read from another library", items, err)
				}
				return
			}
			if err != nil || len(items) != tc.count || tc.count == 2 && items[0].ID == items[1].ID {
				t.Fatal(items, err)
			}
		})
	}
}
