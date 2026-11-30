package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Only the API worker constructs these peers, from operator configuration.
type ImportService struct{ Name, URL, Key string }

func (s DiagnosticSources) ImportServices() []ImportService {
	var services []ImportService
	for _, service := range []ImportService{{"radarr", s.RadarrURL, s.RadarrKey}, {"sonarr", s.SonarrURL, s.SonarrKey}} {
		if service.URL != "" && service.Key != "" {
			services = append(services, service)
		}
	}
	return services
}

func (s ImportService) Scope(seerrURL string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s.Name+"\x00"+s.URL+"\x00"+seerrURL)))
}

type importMedia struct {
	ID, TMDBID, TVDBID   int64
	Title, OriginalTitle string
	Year                 int
	HasFile              *bool
}

type importEpisode struct {
	ID, SeriesID                int64
	SeasonNumber, EpisodeNumber int
	HasFile                     *bool
}

type ImportQueueItem struct {
	ID, MovieID, SeriesID, EpisodeID   int64
	DownloadID, OutputPath, Status     string
	TrackedDownloadState, ErrorMessage string
	Size, SizeLeft                     *float64
	Movie, Series                      importMedia
	Episode                            importEpisode
	StatusMessages                     []struct{ Messages []string }
}

func (q ImportQueueItem) TransferKey() string {
	identity := "download:" + q.DownloadID
	if q.DownloadID == "" {
		identity = "queue:" + strconv.FormatInt(q.ID, 10)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func (q ImportQueueItem) blocked() bool {
	if strings.EqualFold(q.TrackedDownloadState, "importBlocked") {
		return true
	}
	if !strings.EqualFold(q.Status, "completed") || !strings.EqualFold(q.TrackedDownloadState, "importPending") {
		return false
	}
	messages := []string{q.ErrorMessage}
	for _, group := range q.StatusMessages {
		messages = append(messages, group.Messages...)
	}
	return slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(strings.ToLower(m), "manual import") })
}

func (s ImportService) headers() map[string]string {
	return map[string]string{"X-Api-Key": s.Key, "Content-Type": "application/json"}
}

// Return a complete snapshot or an error. Several queue rows can describe
// different episodes of the same download, so retain their multiplicity.
func (c *Client) ImportQueue(ctx context.Context, s ImportService) ([]ImportQueueItem, error) {
	query := url.Values{"pageSize": {"100"}, "sortKey": {"id"}, "sortDirection": {"ascending"}}
	switch s.Name {
	case "radarr":
		query.Set("includeMovie", "true")
		query.Set("includeUnknownMovieItems", "true")
	case "sonarr":
		query.Set("includeSeries", "true")
		query.Set("includeEpisode", "true")
		query.Set("includeUnknownSeriesItems", "true")
	default:
		return nil, ErrDenied
	}
	var rows []ImportQueueItem
	seen := map[int64]bool{}
	total := -1
	for page := 1; page <= 50; page++ {
		query.Set("page", strconv.Itoa(page))
		var data struct {
			Page, PageSize int
			TotalRecords   *int
			Records        []ImportQueueItem
		}
		if err := c.JSON(ctx, "GET", s.URL+"/api/v3/queue?"+query.Encode(), s.headers(), "", &data); err != nil {
			return nil, err
		}
		if data.Page != page || data.PageSize != 100 || data.TotalRecords == nil || *data.TotalRecords > 5000 || len(data.Records) > 100 ||
			len(rows)+len(data.Records) > *data.TotalRecords || (total >= 0 && total != *data.TotalRecords) {
			return nil, ErrIncomplete
		}
		total = *data.TotalRecords
		for _, row := range data.Records {
			if row.ID < 1 || seen[row.ID] {
				return nil, ErrIncomplete
			}
			seen[row.ID] = true
		}
		rows = append(rows, data.Records...)
		if len(rows) == total {
			return rows, nil
		}
		if len(data.Records) != 100 {
			return nil, ErrIncomplete
		}
	}
	return nil, ErrIncomplete
}

// For each blocked transfer, keep a representative and the number of rows
// (including non-blocked rows) that share its download client identity.
type BlockedImport struct {
	ImportQueueItem
	Rows int
}

func BlockedTransfers(queue []ImportQueueItem) []BlockedImport {
	count := map[string]int{}
	for _, row := range queue {
		count[row.TransferKey()]++
	}
	var blocked []BlockedImport
	for _, row := range queue {
		key := row.TransferKey()
		if row.blocked() && count[key] > 0 {
			blocked = append(blocked, BlockedImport{row, count[key]})
			delete(count, key)
		}
	}
	return blocked
}

type ImportDecision struct {
	RequestID, ReviewMediaID int64
	Reason                   string // fixed vocabulary safe for the private admin inbox
	file                     string
	size                     int64
}

func (d ImportDecision) Certain() bool {
	return d.Reason == "" && d.RequestID > 0 && d.file != "" && d.size > 0
}

type importPreview struct {
	Path, DownloadID           string
	Size                       int64
	Movie, Series              importMedia
	Episodes                   []importEpisode
	Rejections                 []struct{ Reason string }
	MovieFileID, EpisodeFileID int64
}

func importFileInDownload(file, root string) bool {
	for _, s := range []string{file, root} {
		if len(s) > 4096 || !path.IsAbs(s) || s == "/" || strings.Contains(s, "\\") || strings.ContainsFunc(s, unicode.IsControl) || path.Clean(s) != s {
			return false
		}
	}
	video := slices.Contains([]string{".mkv", ".mp4", ".m4v", ".avi", ".mov", ".ts", ".m2ts", ".webm"}, strings.ToLower(path.Ext(file)))
	return video && (file == root || strings.HasPrefix(file, root+"/"))
}

func sameMovie(a, b importMedia) bool {
	return a.ID > 0 && a.ID == b.ID && a.TMDBID > 0 && a.TMDBID == b.TMDBID
}
func sameSeries(a, b importMedia) bool {
	return a.ID > 0 && a.ID == b.ID && a.TVDBID > 0 && a.TVDBID == b.TVDBID
}
func sameEpisode(a, b importEpisode) bool {
	return a.ID > 0 && a.ID == b.ID && a.SeriesID > 0 && a.SeriesID == b.SeriesID &&
		a.SeasonNumber == b.SeasonNumber && a.EpisodeNumber > 0 && a.EpisodeNumber == b.EpisodeNumber
}

func (q BlockedImport) matchesRequest(service string, request SeerrRequestedMedia) bool {
	if request.Status != 2 {
		return false
	}
	if service == "radarr" {
		return request.Type == "movie" && q.Movie.ID == q.MovieID && q.MovieID > 0 && request.TMDBID > 0 && q.Movie.TMDBID == request.TMDBID
	}
	return request.Type == "tv" && q.Series.ID == q.SeriesID && q.SeriesID > 0 && request.TVDBID > 0 && q.Series.TVDBID == request.TVDBID &&
		q.EpisodeID > 0 && q.Episode.ID == q.EpisodeID && q.Episode.SeriesID == q.SeriesID && slices.Contains(request.Seasons, q.Episode.SeasonNumber)
}

// The preview is associated with download history. Independently parse the
// basename alone, without supplying a movie, series, folder or download ID.
func (c *Client) InspectImport(ctx context.Context, sources DiagnosticSources, s ImportService, q BlockedImport, requests []SeerrRequestedMedia) (ImportDecision, error) {
	d := ImportDecision{Reason: "request_unverified"}
	var matched SeerrRequestedMedia
	for _, r := range requests {
		if q.matchesRequest(s.Name, r) {
			if matched.ID != 0 {
				return d, nil
			}
			matched = r
		}
	}
	if matched.ID == 0 {
		return d, nil
	}
	d.RequestID = matched.ID
	var fresh diagnosticRequest
	if err := c.JSON(ctx, "GET", fmt.Sprintf("%s/api/v1/request/%d", sources.SeerrURL, matched.ID), map[string]string{"X-Api-Key": sources.SeerrKey}, "", &fresh); err != nil {
		return d, err
	}
	if fresh.ID != matched.ID || fresh.Status != 2 || fresh.Media.ID <= 0 || fresh.RequestedBy.ID != matched.UserID || fresh.Type != matched.Type || fresh.Is4K != matched.Is4K || fresh.Media.TMDBID != matched.TMDBID ||
		(s.Name == "sonarr" && (fresh.Media.TVDBID != matched.TVDBID || !slices.ContainsFunc(fresh.Seasons, func(season struct {
			Number int `json:"seasonNumber"`
		}) bool {
			return season.Number == q.Episode.SeasonNumber
		}))) {
		return d, nil
	}
	if err := c.diagnosticSourceMatches(ctx, sources, fresh, s.Name, s.URL); err != nil {
		return d, err
	}
	d.ReviewMediaID = fresh.Media.ID
	d.Reason = "file_unverified"
	if q.Rows != 1 || !q.blocked() || !strings.EqualFold(q.Status, "completed") || q.Size == nil || q.SizeLeft == nil || *q.Size <= 0 || *q.SizeLeft != 0 ||
		strings.TrimSpace(q.DownloadID) == "" || len(q.DownloadID) > 256 || strings.ContainsFunc(q.DownloadID, unicode.IsControl) {
		return d, nil
	}
	var files []importPreview
	query := url.Values{"downloadId": {q.DownloadID}, "filterExistingFiles": {"true"}}
	if err := c.JSON(ctx, "GET", s.URL+"/api/v3/manualimport?"+query.Encode(), s.headers(), "", &files); err != nil {
		return d, err
	}
	if len(files) != 1 {
		return d, nil
	}
	file := files[0]
	if !importFileInDownload(file.Path, q.OutputPath) || file.DownloadID != q.DownloadID || file.Size <= 0 || file.MovieFileID != 0 || file.EpisodeFileID != 0 || file.Rejections == nil {
		return d, nil
	}
	for _, r := range file.Rejections {
		if !strings.EqualFold(strings.TrimSpace(r.Reason), matchedByIDMessage) {
			return d, nil
		}
	}
	var parsed struct {
		Movie, Series   importMedia
		Episodes        []importEpisode
		ParsedMovieInfo struct {
			MovieTitle string
			Year       int
		}
		ParsedEpisodeInfo struct {
			SeriesTitle    string
			SeasonNumber   int
			EpisodeNumbers []int
		}
	}
	if err := c.JSON(ctx, "GET", s.URL+"/api/v3/parse?"+url.Values{"title": {path.Base(file.Path)}}.Encode(), s.headers(), "", &parsed); err != nil {
		return d, err
	}
	if s.Name == "radarr" {
		title := movieTitle(parsed.ParsedMovieInfo.MovieTitle)
		if !sameMovie(q.Movie, file.Movie) || !sameMovie(q.Movie, parsed.Movie) || parsed.Movie.HasFile == nil || *parsed.Movie.HasFile ||
			parsed.Movie.Year < 1800 || parsed.Movie.Year != parsed.ParsedMovieInfo.Year || title == "" ||
			(title != movieTitle(parsed.Movie.Title) && title != movieTitle(parsed.Movie.OriginalTitle)) {
			return d, nil
		}
	} else {
		title := movieTitle(parsed.ParsedEpisodeInfo.SeriesTitle)
		if !sameSeries(q.Series, file.Series) || !sameSeries(q.Series, parsed.Series) || title == "" || title != movieTitle(parsed.Series.Title) ||
			len(file.Episodes) != 1 || len(parsed.Episodes) != 1 || !sameEpisode(q.Episode, file.Episodes[0]) || !sameEpisode(q.Episode, parsed.Episodes[0]) ||
			parsed.Episodes[0].HasFile == nil || *parsed.Episodes[0].HasFile || parsed.ParsedEpisodeInfo.SeasonNumber != q.Episode.SeasonNumber ||
			!slices.Equal(parsed.ParsedEpisodeInfo.EpisodeNumbers, []int{q.Episode.EpisodeNumber}) {
			return d, nil
		}
	}
	d.Reason, d.file, d.size = "", file.Path, file.Size
	return d, nil
}

// Route a verified Seerr media to its native issue inbox under the service
// identity. Never impersonate the member or publish paths and transfer IDs.
func (c *Client) ReportImport(ctx context.Context, sources DiagnosticSources, media, request int64, reason string) (int64, error) {
	if media <= 0 || request <= 0 {
		return 0, ErrDenied
	}
	message := fmt.Sprintf("Eris — import de la demande #%d à vérifier dans la file de l’application. %s", request, reason)
	body, _ := json.Marshal(map[string]any{"mediaId": media, "issueType": 4, "message": message})
	var receipt struct {
		ID    int64
		Media struct{ ID int64 }
	}
	err := c.JSON(ctx, "POST", sources.SeerrURL+"/api/v1/issue", map[string]string{"X-Api-Key": sources.SeerrKey, "Content-Type": "application/json"}, string(body), &receipt)
	if err != nil {
		return 0, err
	}
	if receipt.ID <= 0 || receipt.Media.ID != media {
		return 0, ErrIncomplete
	}
	return receipt.ID, nil
}

// A command receipt is only acceptance. Check the library file separately.
func (c *Client) ImportFilePresent(ctx context.Context, s ImportService, item, external, episode int64) (bool, error) {
	var media struct {
		ID, TMDBID, TVDBID, MovieFileID int64
		HasFile                         *bool
	}
	read := func(route string, id int64) error {
		return c.JSON(ctx, "GET", fmt.Sprintf("%s/api/v3/%s/%d", s.URL, route, id), s.headers(), "", &media)
	}
	if item <= 0 || external <= 0 {
		return false, ErrIncomplete
	}
	if s.Name == "radarr" {
		if err := read("movie", item); err != nil {
			return false, err
		}
		if media.ID != item || media.TMDBID != external || media.HasFile == nil {
			return false, ErrIncomplete
		}
		return *media.HasFile && media.MovieFileID > 0, nil
	}
	if s.Name != "sonarr" || episode <= 0 {
		return false, ErrIncomplete
	}
	if err := read("series", item); err != nil {
		return false, err
	}
	if media.ID != item || media.TVDBID != external {
		return false, ErrIncomplete
	}
	var ep struct {
		ID, SeriesID, EpisodeFileID int64
		HasFile                     *bool
	}
	if err := c.JSON(ctx, "GET", fmt.Sprintf("%s/api/v3/episode/%d", s.URL, episode), s.headers(), "", &ep); err != nil {
		return false, err
	}
	if ep.ID != episode || ep.SeriesID != item || ep.HasFile == nil {
		return false, ErrIncomplete
	}
	return *ep.HasFile && ep.EpisodeFileID > 0, nil
}

func (c *Client) ImportStillRunning(ctx context.Context, s ImportService, id int64) (bool, error) {
	var cmd struct {
		ID           int64
		Name, Status string
	}
	if err := c.JSON(ctx, "GET", fmt.Sprintf("%s/api/v3/command/%d", s.URL, id), s.headers(), "", &cmd); err != nil {
		return false, err
	}
	if id <= 0 || cmd.ID != id || (s.Name == "radarr" && cmd.Name != "DownloadedMoviesScan") || (s.Name == "sonarr" && cmd.Name != "DownloadedEpisodesScan") {
		return false, ErrIncomplete
	}
	return cmd.Status == "queued" || cmd.Status == "started", nil
}

// Native automatic import of the one verified file. Copy mode preserves the
// source. No identity override, manual-import override or whole-folder scan.
func (c *Client) SubmitImport(ctx context.Context, s ImportService, d ImportDecision) (int64, error) {
	if !d.Certain() {
		return 0, ErrDenied
	}
	name := "DownloadedMoviesScan"
	if s.Name == "sonarr" {
		name = "DownloadedEpisodesScan"
	} else if s.Name != "radarr" {
		return 0, ErrDenied
	}
	body, _ := json.Marshal(map[string]string{"name": name, "path": d.file, "importMode": "copy"})
	var receipt struct {
		ID   int64
		Name string
	}
	if err := c.JSON(ctx, "POST", s.URL+"/api/v3/command", s.headers(), string(body), &receipt); err != nil {
		return 0, err
	}
	if receipt.ID <= 0 || !strings.EqualFold(receipt.Name, name) {
		return 0, ErrIncomplete
	}
	return receipt.ID, nil
}
