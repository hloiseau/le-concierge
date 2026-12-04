package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

// Only this closed event vocabulary crosses to the writer. Private titles,
// watch history, account IDs, mentions, and Plex URLs stay in the API process.
type Notice struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

func (n Notice) Valid() bool {
	return n.Count >= 1 && n.Count <= 100 && (n.Kind == "private_reminders" || n.Kind == "available" || n.Kind == "channel_removal" && n.Count == 1)
}

// A public departure notice has no audience-size evidence. In particular its
// single media item must never be reported as a count of recipients.
var countedAudience = regexp.MustCompile(`(?i)\b(?:un|une|deux|trois|quatre|cinq|six|sept|huit|neuf|dix|plusieurs|quelques|[0-9]+)\s+(?:seule?s?\s+)?(?:personnes?|membres?|destinataires?|abonnées?|abonnés?)(?:$|[^\p{L}])`)

func (n Notice) ValidText(s string) bool {
	return strings.TrimSpace(s) != "" && len(utf16.Encode([]rune(s))) <= 300 && !strings.ContainsAny(s, "@<>") && !strings.Contains(s, "://") && (n.Kind != "channel_removal" || !countedAudience.MatchString(s))
}

type Writer func(context.Context, Notice) (string, error)

func BotWriter(endpoint, secret string) Writer {
	client := &http.Client{Timeout: 22 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, n Notice) (string, error) {
		failure := errors.New("notification voice unavailable")
		if !n.Valid() || len(secret) < 32 {
			return "", failure
		}
		data, _ := json.Marshal(n)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/internal/notification-voice", bytes.NewReader(data))
		if err != nil {
			return "", failure
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return "", failure
		}
		defer resp.Body.Close()
		var out struct{ Text string }
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out) != nil || !n.ValidText(out.Text) {
			return "", failure
		}
		return out.Text, nil
	}
}
