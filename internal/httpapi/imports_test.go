package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/hloiseau/le-concierge/internal/store"
)

func TestBlockedImportWorkerAndPrivateAdminInbox(t *testing.T) {
	for _, mode := range []string{"certain", "ambiguous", "lost receipt", "changed", "already handled", "completed without file", "concurrent"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s := fixture(t)
			s.Config.RadarrURL, s.Config.RadarrAPIKey = "http://arr.test:7878", "arr-key"
			s.Config.AdminIDs = []string{"11111"}
			admin, err := s.Store.Upsert(ctx, "11111", "Admin fixture")
			if err != nil {
				t.Fatal(err)
			}
			const film = `{"id":8,"tmdbId":12,"title":"Northern Mists","year":2018,"hasFile":false}`
			const request = `{"id":7,"type":"movie","status":2,"serverId":0,"requestedBy":{"id":3},"media":{"id":51,"tmdbId":12}}`
			const file = "/incoming/job/Northern.Mists.2018.mkv"
			job := `{"id":4,"movieId":8,"movie":` + film + `,"size":100.0,"sizeleft":0.0,"status":"completed","trackedDownloadState":"importBlocked","downloadId":"fixture-transfer","outputPath":"/incoming/job"}`
			commands, reports, previews, queues := 0, 0, 0, 0
			present := false
			var mu sync.Mutex
			s.Upstream.HTTP.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/api/v3/queue":
					queues++
					if r.Method != "GET" || r.URL.Query().Get("includeMovie") != "true" {
						t.Error("bad queue lookup", r.URL)
					}
					if mode == "already handled" && queues >= 2 {
						return response(200, `{"page":1,"pageSize":100,"totalRecords":0,"records":[]}`), nil
					}
					return response(200, `{"page":1,"pageSize":100,"totalRecords":1,"records":[`+job+`]}`), nil
				case "/api/v1/request":
					return response(200, `{"pageInfo":{"results":1},"results":[`+request+`]}`), nil
				case "/api/v1/request/7":
					return response(200, request), nil
				case "/api/v1/settings/radarr":
					return response(200, `[{"id":0,"hostname":"arr.test","port":7878,"is4k":false}]`), nil
				case "/api/v3/manualimport":
					previews++
					if mode == "ambiguous" || mode == "changed" && previews >= 2 {
						return response(200, "[]"), nil
					}
					return response(200, fmt.Sprintf(`[{"path":%q,"size":90,"downloadId":"fixture-transfer","movie":%s,"rejections":[]}]`, file, film)), nil
				case "/api/v3/parse":
					return response(200, `{"movie":`+film+`,"parsedMovieInfo":{"movieTitle":"Northern Mists","year":2018}}`), nil
				case "/api/v3/command":
					commands++
					if mode == "lost receipt" {
						return response(500, "{}"), nil
					}
					return response(201, `{"id":222,"name":"DownloadedMoviesScan"}`), nil
				case "/api/v3/movie/8":
					return response(200, fmt.Sprintf(`{"id":8,"tmdbId":12,"hasFile":%t,"movieFileId":%d}`, present, 88)), nil
				case "/api/v3/command/222":
					return response(200, `{"id":222,"name":"DownloadedMoviesScan","status":"completed"}`), nil
				case "/api/v1/issue":
					reports++
					var post map[string]any
					if err := json.NewDecoder(r.Body).Decode(&post); err != nil || len(post) != 3 || post["mediaId"] != float64(51) || post["issueType"] != float64(4) || !strings.Contains(fmt.Sprint(post["message"]), "#7") || strings.Contains(fmt.Sprint(post), "/incoming") || r.Header.Get("X-Api-User") != "" {
						t.Error("admin reporting", post, err)
					}
					return response(201, `{"id":14,"media":{"id":51}}`), nil
				default:
					t.Error("unexpected request", r.URL)
					return response(404, "{}"), nil
				}
			})
			sources := s.diagnosticSources()
			service := sources.ImportServices()[0]
			check := func() {
				if e := s.checkImports(ctx, sources, service); e != nil {
					t.Error(e)
				}
			}
			if mode == "concurrent" {
				var runs sync.WaitGroup
				for i := 0; i < 2; i++ {
					runs.Add(1)
					go func() { defer runs.Done(); check() }()
				}
				runs.Wait()
			} else {
				check()
			}
			check()
			cases, e := s.Store.ActiveImportCases(ctx, service.Scope(sources.SeerrURL))
			if e != nil {
				t.Fatal(e)
			}
			if mode == "already handled" {
				if commands != 0 || reports != 0 || len(cases) != 0 {
					t.Fatal("replayed removed item", cases)
				}
				return
			}
			if len(cases) != 1 {
				t.Fatal(cases)
			}
			if mode == "ambiguous" || mode == "changed" || mode == "lost receipt" {
				if (commands == 1) != (mode == "lost receipt") || commands > 1 || cases[0].State != "review" {
					t.Fatal(commands, cases)
				}
				if mode != "changed" && (reports != 1 || cases[0].IssueID != 14) {
					t.Fatal("unreported ambiguity", reports, cases)
				}
				inbox := s.importInbox(ctx, admin, 1)
				if !strings.Contains(inbox, "file #4") || strings.Contains(inbox, file) || (mode != "changed" && !strings.Contains(inbox, "signalement Seerr #14")) {
					t.Fatal(inbox)
				}
				if text := s.importInbox(ctx, store.User{DiscordID: "99999"}, 1); strings.Contains(text, "#4") || !strings.Contains(text, "administrateurs") {
					t.Fatal("inbox exposed", text)
				}
				if mode == "lost receipt" {
					present = true
					check()
					if commands != 1 || reports != 1 {
						t.Fatal("replayed after lost receipt")
					}
					var state string
					if e := s.Store.DB.QueryRow("SELECT state FROM eris_import_cases").Scan(&state); e != nil || state != "present" {
						t.Fatal(state, e)
					}
				}
				return
			}
			if commands != 1 || cases[0].State != "queued" || cases[0].CommandID != 222 || reports != 0 {
				t.Fatal(commands, cases, reports)
			}
			if text := s.importInbox(ctx, admin, 1); !strings.Contains(text, "Aucun import") {
				t.Fatal(text)
			}
			if _, e = s.Store.DB.Exec("UPDATE eris_import_cases SET updated_at=unixepoch()-360"); e != nil {
				t.Fatal(e)
			}
			present = mode != "completed without file"
			check()
			check()
			var state string
			if e := s.Store.DB.QueryRow("SELECT state FROM eris_import_cases").Scan(&state); e != nil {
				t.Fatal(e)
			}
			if present && (state != "present" || reports != 0) || !present && (state != "review" || reports != 1) || commands != 1 {
				t.Fatalf("state=%s reviews=%d imports=%d", state, reports, commands)
			}
		})
	}
}
