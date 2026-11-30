package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestImportRequiresIndependentMatchAndNativeReceipt(t *testing.T) {
	for _, service := range []string{"radarr", "sonarr"} {
		for _, scenario := range []string{"certain", "pending", "wrong owner", "different destination", "ambiguous request", "two files", "outside download", "other transfer", "wrong identity", "wrong name", "existing file", "rejection", "partial", "multiple rows", "lost receipt"} {
			t.Run(service+"/"+scenario, func(t *testing.T) {
				isMovie := service == "radarr"
				movie := map[string]any{"id": 9, "tmdbId": 12, "title": "Northern Mists", "year": 2018, "hasFile": false}
				series := map[string]any{"id": 19, "tvdbId": 34, "title": "Northern Mists"}
				episode := map[string]any{"id": 23, "seriesId": 19, "seasonNumber": 2, "episodeNumber": 4, "hasFile": false}
				name, command, kind := "Northern.Mists.S02E04.mkv", "DownloadedEpisodesScan", "tv"
				if isMovie {
					name, command, kind = "Northern.Mists.2018.mkv", "DownloadedMoviesScan", "movie"
				}
				const directory = "/incoming/task"
				file := directory + "/" + name
				preview := map[string]any{"path": file, "size": 90, "downloadId": "transfer-a", "rejections": []string{}, "movie": movie, "series": series, "episodes": []any{episode}}
				switch scenario {
				case "outside download":
					preview["path"] = "/incoming/task-other/" + name
				case "other transfer":
					preview["downloadId"] = "transfer-b"
				case "rejection":
					preview["rejections"] = []any{map[string]string{"reason": "Space unavailable"}}
				}
				posts := 0
				remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("X-Api-Key") != "fixture" {
						t.Error("missing service credential")
					}
					var result any
					switch r.URL.Path {
					case "/api/v1/request/7":
						owner := 3
						if scenario == "wrong owner" {
							owner = 4
						}
						result = map[string]any{"id": 7, "type": kind, "status": 2, "serverId": 0, "requestedBy": map[string]int{"id": owner}, "media": map[string]int{"id": 71, "tmdbId": 12, "tvdbId": 34}, "seasons": []any{map[string]int{"seasonNumber": 2}}}
					case "/api/v1/settings/" + service:
						address, _ := url.Parse("http://" + r.Host)
						port, _ := strconv.Atoi(address.Port())
						result = []any{map[string]any{"id": 0, "hostname": address.Hostname(), "port": port, "is4k": scenario == "different destination"}}
					case "/api/v3/manualimport":
						if len(r.URL.Query()) != 2 || r.URL.Query().Get("downloadId") != "transfer-a" || r.URL.Query().Get("filterExistingFiles") != "true" {
							t.Errorf("preview overrides %v", r.URL.Query())
						}
						result = []any{preview}
						if scenario == "two files" {
							result = []any{preview, preview}
						}
					case "/api/v3/parse":
						if len(r.URL.Query()) != 1 || r.URL.Query().Get("title") != name {
							t.Errorf("parser given more than the basename %v", r.URL.Query())
						}
						canonical := "Northern Mists"
						if scenario == "wrong name" {
							canonical = "Another Film"
						}
						if scenario == "existing file" {
							movie["hasFile"], episode["hasFile"] = true, true
						}
						if scenario == "wrong identity" {
							movie["tmdbId"], episode["id"] = 15, 29
						}
						result = map[string]any{"movie": movie, "series": series, "episodes": []any{episode}, "parsedMovieInfo": map[string]any{"movieTitle": canonical, "year": 2018}, "parsedEpisodeInfo": map[string]any{"seriesTitle": canonical, "seasonNumber": 2, "episodeNumbers": []int{4}}}
					case "/api/v3/command":
						posts++
						var body map[string]string
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != "POST" || len(body) != 3 || body["name"] != command || body["path"] != file || body["importMode"] != "copy" {
							t.Errorf("unexpected import %v %v", body, err)
						}
						if scenario == "lost receipt" {
							w.WriteHeader(500)
							return
						}
						result = map[string]any{"id": 27, "name": command}
					default:
						t.Errorf("unexpected endpoint %s", r.URL)
						w.WriteHeader(404)
						return
					}
					_ = json.NewEncoder(w).Encode(result)
				}))
				defer remote.Close()
				s := ImportService{Name: service, URL: remote.URL, Key: "fixture"}
				sources := DiagnosticSources{SeerrURL: remote.URL, SeerrKey: "fixture"}
				size, left := 100.0, 0.0
				job := BlockedImport{Rows: 1, ImportQueueItem: ImportQueueItem{ID: 29, Status: "completed", TrackedDownloadState: "importBlocked", OutputPath: directory, DownloadID: "transfer-a", Size: &size, SizeLeft: &left,
					MovieID: 9, Movie: importMedia{ID: 9, TMDBID: 12}, SeriesID: 19, Series: importMedia{ID: 19, TVDBID: 34}, EpisodeID: 23, Episode: importEpisode{ID: 23, SeriesID: 19, SeasonNumber: 2, EpisodeNumber: 4}}}
				req := SeerrRequestedMedia{ID: 7, UserID: 3, Type: kind, TMDBID: 12, TVDBID: 34, Seasons: []int{2}, Status: 2}
				if scenario == "pending" {
					req.Status = 1
				}
				if scenario == "partial" {
					left = 1
				}
				if scenario == "multiple rows" {
					job.Rows = 2
				}
				requests := []SeerrRequestedMedia{req}
				if scenario == "ambiguous request" {
					other := req
					other.ID = 8
					requests = append(requests, other)
				}
				client := New()
				ctx := context.Background()
				d, inspectErr := client.InspectImport(ctx, sources, s, job, requests)
				want := scenario == "certain" || scenario == "lost receipt"
				if d.Certain() != want || want && inspectErr != nil {
					t.Fatalf("decision %+v %v", d, inspectErr)
				}
				receipt, err := client.SubmitImport(ctx, s, d)
				if want && posts != 1 || !want && posts != 0 {
					t.Fatalf("unexpected posts %d", posts)
				}
				if scenario == "certain" {
					if err != nil || receipt != 27 {
						t.Fatal(receipt, err)
					}
				} else if err == nil || receipt != 0 {
					t.Fatal("reported false success", receipt, err)
				}
			})
		}
	}
}

func TestBlockedTransfersCountAllRowsWithSameDownload(t *testing.T) {
	rows := []ImportQueueItem{{ID: 1, DownloadID: "a", TrackedDownloadState: "importBlocked"}, {ID: 2, DownloadID: "a", Status: "downloading"}, {ID: 3, DownloadID: "b", Status: "completed", TrackedDownloadState: "importPending", ErrorMessage: "Manual import required"}, {ID: 4, DownloadID: "c", Status: "completed", TrackedDownloadState: "importPending"}}
	group := BlockedTransfers(rows)
	if len(group) != 2 || group[0].Rows != 2 || group[1].Rows != 1 || group[0].TransferKey() == group[1].TransferKey() {
		t.Fatal(group)
	}
}
