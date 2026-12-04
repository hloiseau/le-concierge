package discord

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/hloiseau/le-concierge/internal/notifications"
)

func (b *Bot) notificationVoice(w http.ResponseWriter, r *http.Request) {
	if len(b.Config.BotAPISecret) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.Config.BotAPISecret)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(24 * time.Second))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	dec.DisallowUnknownFields()
	var n notifications.Notice
	if dec.Decode(&n) != nil || dec.Decode(new(any)) != io.EOF || !n.Valid() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	intent := map[string]string{
		"channel_removal":   "Préviens les personnes concernées dans le salon du retrait estimé du média indiqué.",
		"private_reminders": "Écris au destinataire en MP au sujet de ses rappels média. Il peut consulter les détails joints.",
		"available":         "Préviens en MP que le ou les médias suivis indiqués viennent d’être repérés disponibles sur Plex.",
	}[n.Kind]
	text, err := b.Eris.Explain(ctx, intent+" Écris une phrase courte. Les détails vérifiés sont joints en dessous. N’invente ni titre ni lien et n’ajoute pas de mention.", map[string]int{"nombre": n.Count})
	if err != nil || !notifications.ValidNoticeText(text) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
}
