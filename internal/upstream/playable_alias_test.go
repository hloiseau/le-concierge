package upstream

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFrenchAliasRequiresPersonalPlexPlayback(t *testing.T) {
	for _, mode := range []string{"playable", "hidden", "wrong film", "only global flag", "homonyms"} {
		t.Run(mode, func(t *testing.T) {
			plexReads := 0
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation")
				}
				switch r.URL.Path {
				case "/api/v1/user":
					fmt.Fprint(w, `{"pageInfo":{"results":1},"results":[{"id":7,"plexId":3}]}`)
				case "/api/v1/auth/me":
					fmt.Fprint(w, `{"id":7}`)
				case "/api/v1/search":
					if r.URL.Query().Get("language") != "fr-FR" || r.Header.Get("X-Api-User") != "7" {
						t.Error("wrong catalog")
					}
					candidate := `{"id":12,"mediaType":"movie","title":"Les Brumes","originalTitle":"Northern Mists"}`
					if mode == "homonyms" {
						candidate += `,{"id":15,"mediaType":"movie","title":"Les Brumes","originalTitle":"Mist"}`
					}
					fmt.Fprint(w, `{"results":[`+candidate+`]}`)
				case "/api/v1/movie/12":
					key := "42"
					if mode == "only global flag" {
						key = ""
					}
					fmt.Fprintf(w, `{"id":12,"title":"Northern Mists","mediaInfo":{"mediaType":"movie","tmdbId":12,"status":5,"ratingKey":%q}}`, key)
				case "/identity":
					fmt.Fprint(w, `{"MediaContainer":{"machineIdentifier":"server-a"}}`)
				case "/library/metadata/42":
					plexReads++
					if r.Header.Get("X-Plex-Token") != "personal" {
						t.Error("wrong Plex library")
					}
					if mode == "hidden" {
						w.WriteHeader(404)
						return
					}
					guid := "tmdb://12"
					if mode == "wrong film" {
						guid = "tmdb://15"
					}
					fmt.Fprintf(w, `{"MediaContainer":{"size":1,"Metadata":[{"ratingKey":"42","type":"movie","Guid":[{"id":%q}],"Media":[{"Part":[{"key":"/library/parts/1/video.mkv","exists":true,"accessible":true}]}]}]}}`, guid)
				default:
					t.Error("unexpected read", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer remote.Close()
			sources := DiagnosticSources{SeerrURL: remote.URL, SeerrKey: "key", PlexURL: remote.URL, PlexServerID: "server-a"}
			got, err := New().PlayableAlias(context.Background(), sources, Grant{ServerToken: "personal"}, "3", "Les Brumes", "movie")
			if mode == "playable" {
				if err != nil || got.Title != "Les Brumes" || got.URL == "" || plexReads != 1 {
					t.Fatal(got, err)
				}
			} else if err == nil || got.Title != "" {
				t.Fatal("false playable", got, err)
			}
		})
	}
}
