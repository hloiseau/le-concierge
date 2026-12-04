package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/eris"
	"github.com/hloiseau/le-concierge/internal/upstream"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Bot struct {
	Eris            *eris.Chat
	Config          config.Config
	Client          *http.Client
	mu              sync.Mutex
	activeTimeouts  sync.Map
	seen            map[string]time.Time
	interestBusy    map[string]bool
	erisWorkers     int
	erisPublic      map[string]*erisPublicTurn
	erisAmbient     map[string]*erisAmbientTurn
	interestRetryAt time.Time
	slots           chan struct{}
	workers         sync.WaitGroup
}

func NewBot(c config.Config) *Bot {
	chat := eris.New(c.ErisAPIURL, c.ErisAPIKey, c.ErisModel)
	chat.V2, chat.Protocol, chat.KeyFile = c.ErisProfile == "v2", c.ErisProtocol, c.ErisKeyFile
	return &Bot{Config: c, Eris: chat, Client: upstream.New().HTTP, seen: map[string]time.Time{}, interestBusy: map[string]bool{}, slots: make(chan struct{}, 8)}
}
func (b *Bot) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200); _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("POST /interactions", b.interaction)
	mux.HandleFunc("POST /internal/notification-voice", b.notificationVoice)
	return mux
}
func (b *Bot) Wait() { b.workers.Wait() }
func (b *Bot) interaction(w http.ResponseWriter, r *http.Request) {
	body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if e != nil {
		http.Error(w, "invalid body", 400)
		return
	}
	timestamp, signature := r.Header.Get("X-Signature-Timestamp"), r.Header.Get("X-Signature-Ed25519")
	i, e := Verify(b.Config.DiscordPublicKey, timestamp, signature, body, time.Now())
	if e != nil || i.ApplicationID != b.Config.DiscordClientID {
		http.Error(w, "invalid signature", 401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if i.Type == 1 {
		_ = json.NewEncoder(w).Encode(map[string]int{"type": 1})
		return
	}
	command, offset, commandErr := Command(i)
	var choices []config.DiscordInterest
	var interestAction string
	if (i.Type == 2 && i.Data.Name == "salons") || (i.Type == 3 && strings.HasPrefix(i.Data.CustomID, "interests:")) {
		choices, commandErr = b.interestCatalog().Choices()
		if commandErr == nil {
			interestAction, commandErr = b.interestAction(i, choices)
		}
		command = "salons"
	}
	if commandErr != nil || !b.allowedInteraction(i, command) || !config.Snowflake(i.Member.User.ID) || !config.Snowflake(i.ID) || len(i.Token) < 8 || len(i.Token) > 4096 {
		http.Error(w, "unsupported interaction", 403)
		return
	}
	if !b.rememberEvent(i.ID) {
		http.Error(w, "duplicate interaction", 409)
		return
	}
	if command == "salons" {
		b.handleInterests(w, i, choices, interestAction)
		return
	}
	if command == "eris-salon" {
		b.handleErisChannel(w, i)
		return
	}
	if command == "eris" {
		b.handleEris(w, i, eris.ToolRequest{Interaction: body, Timestamp: timestamp, Signature: signature})
		return
	}
	// Help uses the local command inventory even if the Hub API is unavailable.
	if command == "aide" {
		help := Help(b.Config.PublicOrigin, b.Config.Services)
		if i.GuildID != b.Config.DiscordGuildID {
			help = erisChatHelp
		} else if len(b.Config.DiscordInterests) > 0 || b.Config.DiscordInterestsStateFile != "" {
			help = "/salons — Choisir ou quitter vos salons thématiques, sans compte Plex.\n\n" + help
		}
		b.deferredReceipt(w, i, help)
		return
	}
	select {
	case b.slots <- struct{}{}:
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// Discord supports an empty 202 when the callback is sent separately.
	// Wait for that callback's success before editing @original: flushing an
	// inline type-5 response does not prove Discord has created the message.
	w.WriteHeader(http.StatusAccepted)
	b.workers.Add(1)
	go func() {
		defer b.workers.Done()
		defer func() { <-b.slots }()
		ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
		defer cancel()
		if !b.acknowledge(ctx, i) {
			return
		}
		req, e := http.NewRequestWithContext(ctx, "POST", b.Config.BotAPIURL+"/internal/discord", bytes.NewReader(body))
		if e != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+b.Config.BotAPISecret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Signature-Timestamp", timestamp)
		req.Header.Set("X-Signature-Ed25519", signature)
		reply := Message("Le service est momentanément indisponible. Réessayez plus tard.")
		publicContent := ""
		// Personal source reads can take 20 seconds; keep Discord's shorter timeout.
		apiClient := *b.Client
		apiClient.Timeout = 22 * time.Second
		resp, e := apiClient.Do(req)
		if e == nil {
			if resp.StatusCode == 200 {
				var m struct {
					Content          string             `json:"content"`
					PublicContent    string             `json:"publicContent"`
					Pagination       *RequestPagination `json:"pagination"`
					RecentPagination *RecentPagination  `json:"recentPagination"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&m) == nil && len(m.Content) > 0 && len([]rune(m.Content)) <= 2000 {
					reply = Message(m.Content)
					options, _ := CommandOptions(i)
					if options.Public && PublicCommand(command) && len([]rune(m.PublicContent)) <= 2000 {
						publicContent = m.PublicContent
					}
					if command == "mes-demandes" && m.Pagination != nil && m.Pagination.Offset == offset && m.Pagination.Status == options.Status {
						reply["components"] = m.Pagination.Components(i.Member.User.ID)
					}
					if command == "nouveautes" && m.RecentPagination != nil && m.RecentPagination.Offset == offset {
						reply["components"] = m.RecentPagination.Components(i.Member.User.ID)
					}
				}
			}
			resp.Body.Close()
		}
		if publicContent != "" {
			reply = Message("Résultat prêt à partager dans ce salon.")
		}
		// Complete the private defer before creating a public followup: Discord
		// otherwise edits the deferred reply and preserves its private visibility.
		if !b.webhook(ctx, i, "PATCH", "/messages/@original", reply) || publicContent == "" {
			return
		}
		publicReply := Message(publicContent)
		publicReply["flags"] = 0
		confirmation := "Publication non confirmée. Vérifiez le salon avant de réessayer."
		if b.webhook(ctx, i, "POST", "", publicReply) {
			confirmation = "Résultat partagé dans ce salon."
		}
		b.webhook(ctx, i, "PATCH", "/messages/@original", Message(confirmation))
	}()
}

func (b *Bot) rememberEvent(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for key, expires := range b.seen {
		if now.After(expires) {
			delete(b.seen, key)
		}
	}
	if _, duplicate := b.seen[id]; duplicate || len(b.seen) >= 10000 {
		return false
	}
	b.seen[id] = now.Add(5 * time.Minute)
	return true
}

func (b *Bot) webhook(ctx context.Context, i Interaction, method, path string, message map[string]any) bool {
	facts, _ := message["content"].(string)
	text, err := b.Eris.WriteReceipt(ctx, "/"+i.Data.Name, facts)
	if err != nil {
		slog.Warn("Discord reply composition unavailable", "command", i.Data.Name)
		if method == http.MethodPatch && (i.Type != 3 || i.Data.CustomID == "interests:open") {
			b.dismissReply(ctx, i)
		}
		return false
	}
	message["content"] = text
	_, ok := b.webhookReply(ctx, i, method, path, message)
	return ok
}

// Acknowledge promptly. Only authored text may complete the private reply.
func (b *Bot) deferredReceipt(w http.ResponseWriter, i Interaction, facts string) {
	select {
	case b.slots <- struct{}{}:
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	b.workers.Add(1)
	go func() {
		defer b.workers.Done()
		defer func() { <-b.slots }()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if b.acknowledge(ctx, i) {
			b.webhook(ctx, i, http.MethodPatch, "/messages/@original", Message(facts))
		}
	}()
}

func (b *Bot) dismissReply(ctx context.Context, i Interaction) {
	target := "https://discord.com/api/v10/webhooks/" + i.ApplicationID + "/" + url.PathEscape(i.Token) + "/messages/@original"
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, target, nil)
	if err == nil {
		if resp, err := b.Client.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

func (b *Bot) webhookReply(ctx context.Context, i Interaction, method, path string, message map[string]any) (string, bool) {
	encoded, _ := json.Marshal(message)
	// Webhook token is provided in a signed Discord interaction, never in a log.
	target := "https://discord.com/api/v10/webhooks/" + i.ApplicationID + "/" + url.PathEscape(i.Token) + path
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(encoded))
		if err != nil {
			return "", false
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := b.Client.Do(req)
		if err != nil {
			slog.Warn("Discord reply failed")
			return "", false
		}
		status := resp.StatusCode
		var retry struct {
			After float64 `json:"retry_after"`
			Code  int     `json:"code"`
		}
		var delivered struct {
			ID string `json:"id"`
		}
		if status >= 400 {
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&retry)
		} else {
			_ = json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&delivered)
		}
		resp.Body.Close()
		if status >= 200 && status < 300 {
			return delivered.ID, true
		}
		if status != 429 || retry.After <= 0 || retry.After > 5 {
			slog.Warn("Discord reply rejected", "status", status, "discord_code", retry.Code)
			return "", false
		}
		select {
		case <-time.After(time.Duration(retry.After * float64(time.Second))):
		case <-ctx.Done():
			return "", false
		}
	}
	return "", false
}

// acknowledge has its own short deadline to respect Discord's initial-response window.
func (b *Bot) acknowledge(ctx context.Context, i Interaction) bool {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	target := "https://discord.com/api/v10/interactions/" + i.ID + "/" + url.PathEscape(i.Token) + "/callback"
	callback := `{"type":5,"data":{"flags":64}}`
	if i.Type == 3 && i.Data.CustomID != "interests:open" {
		callback = `{"type":6}`
	}
	if i.Type == 3 && strings.HasPrefix(i.Data.CustomID, "eris:") && i.Message.Flags&64 == 0 {
		// A click gets its own public reply; another member cannot overwrite the original.
		callback = `{"type":5}`
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, strings.NewReader(callback))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.Client.Do(req)
	if err != nil {
		slog.Warn("Discord acknowledgement failed")
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return true
	}
	var detail struct {
		Code int `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&detail)
	slog.Warn("Discord acknowledgement rejected", "status", resp.StatusCode, "discord_code", detail.Code)
	return false
}

func (b *Bot) Register(ctx context.Context) error {
	if b.Config.DiscordBotToken == "" {
		return errors.New("DISCORD_BOT_TOKEN is required to register commands")
	}
	commands := []map[string]any{
		{"name": "eris-salon", "description": "Régler la participation spontanée d'Eris dans ce salon", "type": 1, "default_member_permissions": "8", "options": []map[string]any{
			{"name": "participation", "description": "Activer, désactiver ou consulter le réglage", "type": 3, "choices": []map[string]any{{"name": "Activer", "value": "activer"}, {"name": "Désactiver", "value": "desactiver"}, {"name": "État", "value": "etat"}}},
		}},
		{"name": "eris", "description": "Discuter en privé avec Eris", "type": 1, "options": []map[string]any{
			{"name": "message", "description": "Votre message pour Eris", "type": 3, "min_length": 1, "max_length": 500},
			{"name": "oublier", "description": "Effacer votre conversation avant de reprendre", "type": 5},
		}},
		{"name": "aide", "description": "Guides, services et liaison des comptes", "type": 1},
		{"name": "mes-demandes", "description": "Consulter vos demandes Seerr", "type": 1, "options": []map[string]any{
			{"name": "etat", "description": "Filtrer toutes vos demandes par état", "type": 3, "choices": []map[string]any{
				{"name": "Tous les états", "value": "all"},
				{"name": "En attente", "value": "pending"},
				{"name": "Approuvée", "value": "approved"},
				{"name": "En cours", "value": "processing"},
				{"name": "Disponibilité partielle", "value": "partial"},
				{"name": "Disponible", "value": "available"},
				{"name": "Refusée", "value": "declined"},
				{"name": "En erreur", "value": "error"},
				{"name": "État inconnu", "value": "unknown"},
			}},
		}},
		{"name": "a-voir", "description": "Voir vos contenus avant leur départ estimé de Plex", "type": 1},
		{"name": "nouveautes", "description": "Voir les derniers ajouts Plex autorisés", "type": 1},
		{"name": "surprise", "description": "Tirer un titre dans votre catalogue Plex", "type": 1, "options": []map[string]any{
			{"name": "type", "description": "Films ou séries (les deux par défaut)", "type": 3, "choices": []map[string]any{{"name": "Film", "value": "movie"}, {"name": "Série", "value": "show"}}},
		}},
		{"name": "recap", "description": "Voir les ajouts des sept jours terminés, en heure de Paris", "type": 1},
		{"name": "diagnostic", "description": "Consulter les imports à vérifier ou diagnostiquer une demande (administrateur)", "type": 1, "default_member_permissions": "8", "options": []map[string]any{
			{"name": "demande", "description": "Identifiant de la demande Seerr", "type": 4, "min_value": 1, "max_value": 2147483647},
			{"name": "page", "description": "Page de la file privée des imports à vérifier", "type": 4, "min_value": 1, "max_value": 1001},
		}},
		{"name": "livres", "description": "Chercher dans votre catalogue Grimmory", "type": 1, "options": []map[string]any{
			{"name": "recherche", "description": "Titre, auteur, série ou ISBN", "type": 3, "required": false, "min_length": 1, "max_length": 200},
			{"name": "page", "description": "Page du catalogue", "type": 4, "required": false, "min_value": 1, "max_value": 1001},
		}},
		{"name": "demander-livre", "description": "Choisir et confirmer une édition dans Shelfmark", "type": 1, "options": []map[string]any{
			{"name": "recherche", "description": "Titre, auteur ou ISBN à rechercher dans Shelfmark", "type": 3, "required": true, "min_length": 1, "max_length": 200},
		}},
	}
	if len(b.Config.DiscordInterests) > 0 || b.Config.DiscordInterestsStateFile != "" {
		commands = append(commands, map[string]any{"name": "salons", "description": "Choisir ou quitter vos salons par centre d’intérêt", "type": 1})
	}
	for _, command := range commands {
		if PublicCommand(command["name"].(string)) {
			options, _ := command["options"].([]map[string]any)
			command["options"] = append(options, map[string]any{"name": "public", "description": "Partager le résultat dans ce salon (privé par défaut)", "type": 5})
		}
	}
	// Register each guild independently: an inaccessible extra guild must not
	// prevent updates in the primary guild or other allowed guilds.
	result := b.registerGuild(ctx, b.Config.DiscordGuildID, commands)
	var chatCommands []map[string]any
	for _, command := range commands {
		if chatCommand(command["name"].(string)) {
			if command["name"] == "aide" {
				command = map[string]any{"name": "aide", "description": "Comment discuter avec Eris", "type": 1}
			}
			chatCommands = append(chatCommands, command)
		}
	}
	for _, guild := range b.Config.DiscordChatGuildIDs {
		result = errors.Join(result, b.registerGuild(ctx, guild, chatCommands))
	}
	return result
}

func (b *Bot) registerGuild(ctx context.Context, guild string, commands []map[string]any) error {
	raw, _ := json.Marshal(commands)
	req, e := http.NewRequestWithContext(ctx, "PUT", "https://discord.com/api/v10/applications/"+b.Config.DiscordClientID+"/guilds/"+guild+"/commands", strings.NewReader(string(raw)))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bot "+b.Config.DiscordBotToken)
	req.Header.Set("Content-Type", "application/json")
	r, e := b.Client.Do(req)
	if e != nil {
		return errors.New("Discord registration unavailable")
	}
	defer r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		return errors.New("Discord rejected command registration; verify app/guild permissions")
	}
	return nil
}
