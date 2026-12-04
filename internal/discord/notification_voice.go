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
	var purpose string
	var facts map[string]any
	switch n.Kind {
	case "channel_removal":
		purpose = "Dans le salon, donne l’occasion de regarder le titre avant son départ."
		facts = map[string]any{"départ_du_catalogue": "prévu, date estimée dans la fiche"}
	case "private_reminders":
		purpose = "En MP, donne-lui envie de jeter un œil aux titres pour lesquels c’est le moment de faire un point."
		facts = map[string]any{"nombre_de_rappels_joints": n.Count}
	case "available":
		purpose = "En MP, retrouve la personne qui attendait de pouvoir regarder les titres de la fiche."
		facts = map[string]any{"disponibles_sur_Plex_maintenant": n.Count}
	}
	text, err := b.Eris.WriteNotice(ctx, purpose, facts)
	if err != nil || !n.ValidText(text) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
}
