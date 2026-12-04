package proxy

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func init() {
	functions.HTTP("DiscordProxy", instrumented("DiscordProxy", handleDiscord))
}

// interaction : ce que Discord envoie (seuls les champs utiles au worker).
type interaction struct {
	ID            string `json:"id"`
	ApplicationID string `json:"application_id"`
	Type          int    `json:"type"`
	Token         string `json:"token"`
	GuildID       string `json:"guild_id"`
	ChannelID     string `json:"channel_id"`
	Data          struct {
		Name    string          `json:"name"`
		Options json.RawMessage `json:"options"`
	} `json:"data"`
	// Member est rempli dans un serveur, User en message privé.
	Member *struct {
		User  discordAccount `json:"user"`
		Roles []string       `json:"roles"`
	} `json:"member"`
	User *discordAccount `json:"user"`
}

// discordAccount : l'utilisateur d'une interaction signée.
type discordAccount struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
}

// discordCommand : l'événement publié pour le worker.
type discordCommand struct {
	InteractionID string          `json:"interaction_id"`
	ApplicationID string          `json:"application_id"`
	Token         string          `json:"token"` // sert au worker à répondre dans Discord, ne jamais le loguer
	Command       string          `json:"command"`
	Options       json.RawMessage `json:"options,omitempty"`
	UserID        string          `json:"user_id"`
	Roles         []string        `json:"roles"` // pour les vérifications admin du worker
	GuildID       string          `json:"guild_id,omitempty"`
	ChannelID     string          `json:"channel_id,omitempty"`
}

// userID et roles viennent de la requête signée, jamais d'un champ fourni par l'utilisateur.
func (it interaction) userID() string {
	return it.account().ID
}

// account : Member dans un serveur, User en message privé ; vide si aucun des deux.
func (it interaction) account() discordAccount {
	if it.Member != nil {
		return it.Member.User
	}
	if it.User != nil {
		return *it.User
	}
	return discordAccount{}
}

// signatureMaxAge : écart maximal accepté entre l'horodatage signé par Discord et l'heure de la fonction. Une requête
// valide capturée ne peut plus être rejouée au-delà (Discord recommande ce contrôle de fraîcheur).
const signatureMaxAge = 5 * time.Minute

func verifySignature(r *http.Request, body []byte) bool {
	return verifySignatureAt(r, body, time.Now())
}

func verifySignatureAt(r *http.Request, body []byte, now time.Time) bool {
	// 1. clé publique : variable d'environnement DISCORD_PUBLIC_KEY, en hexadécimal
	pub, err := hex.DecodeString(os.Getenv("DISCORD_PUBLIC_KEY"))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}

	// 2. signature : en-tête X-Signature-Ed25519, en hexadécimal
	sig, err := hex.DecodeString(r.Header.Get("X-Signature-Ed25519"))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}

	// 3. horodatage : en-tête X-Signature-Timestamp
	ts := r.Header.Get("X-Signature-Timestamp")
	if ts == "" {
		return false
	}

	// 3 bis. fraîcheur : l'horodatage est en secondes Unix, il doit être proche de l'heure actuelle (dans les deux sens)
	sent, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(sent, 0))
	if age > signatureMaxAge || age < -signatureMaxAge {
		return false
	}

	// 4. le message signé : horodatage + corps brut
	msg := append([]byte(ts), body...)

	return ed25519.Verify(pub, msg, sig)
}

// commandOption : une option d'une commande slash, par exemple {"name":"x","type":4,"value":10}.
type commandOption struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
}

// drawFromOptions lit x, y et color dans les options de /draw.
// Une option absente laisse le champ vide : c'est validate qui la refuse.
func drawFromOptions(raw json.RawMessage) (drawRequest, error) {
	var opts []commandOption
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return drawRequest{}, errors.New("options illisibles")
		}
	}

	var req drawRequest
	for _, o := range opts {
		switch o.Name {
		case "x", "y":
			var n int
			if err := json.Unmarshal(o.Value, &n); err != nil {
				return drawRequest{}, fmt.Errorf("%s doit être un entier", o.Name)
			}
			if o.Name == "x" {
				req.X = &n
			} else {
				req.Y = &n
			}
		case "color":
			var n int
			if err := json.Unmarshal(o.Value, &n); err != nil {
				return drawRequest{}, errors.New("color doit être un numéro de la palette")
			}
			req.Color = &n
		}
	}
	return req, nil
}

// discordReply répond tout de suite à l'interaction (type 4).
// ephemeral : seul l'utilisateur voit le message (erreurs). Un statut HTTP d'erreur s'afficherait
// comme « L'application ne répond plus » : on répond donc toujours 200 avec un message lisible.
func discordReply(w http.ResponseWriter, content string, ephemeral bool) {
	data := map[string]any{"content": content}
	if ephemeral {
		data["flags"] = 64
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": 4, "data": data})
}

// deferredReply : accusé différé (type 5). Les réponses aux commandes admin ne sont visibles que de leur auteur.
func deferredReply(command string) map[string]any {
	if command == "admin" {
		return map[string]any{"type": 5, "data": map[string]int{"flags": 64}}
	}
	return map[string]any{"type": 5}
}

// handleDiscordDraw valide /draw, publie le même drawEvent que le chemin web, et répond directement.
func handleDiscordDraw(w http.ResponseWriter, r *http.Request, it interaction, correlationID string) {
	req, err := drawFromOptions(it.Data.Options)
	msg := ""
	if err != nil {
		msg = err.Error()
	} else {
		msg = validate(req)
	}
	if msg != "" {
		logger.WarnContext(r.Context(), "draw refusé", "correlation_id", correlationID, "user_id", it.userID(), "reason", msg)
		discordReply(w, msg, true)
		return
	}
	// Discord impose 3 secondes : la lecture de la pause et la publication partagent ces 2 secondes
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	paused, err := isPaused(ctx)
	if err != nil {
		discordReply(w, "Impossible d'envoyer le pixel, réessayez.", true)
		return
	}
	if paused {
		logger.Info("draw refusé : pause", "correlation_id", correlationID, "user_id", it.userID())
		discordReply(w, "Le dessin est en pause.", true)
		return
	}

	eventID := newID()
	a := it.account()
	evt := drawEvent{X: *req.X, Y: *req.Y, Color: *req.Color, UserID: a.ID, UserName: a.Username, UserAvatar: a.Avatar}
	if err := publish(ctx, evt, eventID, correlationID); err != nil {
		logger.ErrorContext(r.Context(), "publication impossible", "correlation_id", correlationID, "event_id", eventID, "command", "draw", "error", err.Error())
		discordReply(w, "Impossible d'envoyer le pixel, réessayez.", true)
		return
	}

	logger.InfoContext(r.Context(), "pixel.draw accepté", "correlation_id", correlationID, "event_id", eventID, "user_id", evt.UserID, "x", evt.X, "y", evt.Y)
	discordReply(w, fmt.Sprintf("Pixel envoyé en (%d, %d) : %s", evt.X, evt.Y, colorName(evt.Color)), false)
}

func handleDiscord(w http.ResponseWriter, r *http.Request) {
	correlationID := r.Header.Get("X-Correlation-Id")
	if correlationID == "" {
		correlationID = newID()
	}
	w.Header().Set("X-Correlation-Id", correlationID)

	// GET : sonde de réchauffage de la gateway (Cloud Scheduler, voir infra/serverless/warmer.tf). Aucune donnée,
	// aucun effet : elle sert seulement à garder la gateway éveillée (premier appel après 40 min : ~3 s, au-delà du
	// délai de Discord). Les vraies interactions restent des POST signés.
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if r.Method != http.MethodPost {
		logger.WarnContext(r.Context(), "méthode refusée", "correlation_id", correlationID, "method", r.Method)
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST uniquement", "correlation_id": correlationID})
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		logger.WarnContext(r.Context(), "corps illisible", "correlation_id", correlationID)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "corps illisible", "correlation_id": correlationID})
		return
	}

	if !verifySignature(r, body) {
		logger.WarnContext(r.Context(), "signature invalide", "correlation_id", correlationID)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "signature invalide", "correlation_id": correlationID})
		return
	}

	var it interaction
	if err := json.Unmarshal(body, &it); err != nil {
		logger.WarnContext(r.Context(), "JSON invalide", "correlation_id", correlationID)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON invalide", "correlation_id": correlationID})
		return
	}

	// Délai entre la création de l'interaction chez Discord et son arrivée ici : le budget de 3 s court depuis
	// cette création, pas depuis notre réception. Un délai déjà élevé à l'arrivée explique une erreur « ne répond plus »
	// que nos propres durées (quelques ms) ne montrent pas.
	if age, ok := interactionAge(it.ID, time.Now()); ok {
		trace.SpanFromContext(r.Context()).SetAttributes(attribute.Int64("discord.arrival_delay_ms", age.Milliseconds()))
		level := slog.LevelInfo
		if age > time.Second {
			level = slog.LevelWarn
		}
		logger.Log(r.Context(), level, "interaction reçue", "correlation_id", correlationID, "arrival_delay_ms", age.Milliseconds(), "type", it.Type)
	}

	switch it.Type {
	case 1: // PING : Discord vérifie que l'endpoint répond
		logger.InfoContext(r.Context(), "ping discord", "correlation_id", correlationID)
		writeJSON(w, http.StatusOK, map[string]int{"type": 1})
	case 2: // commande slash : on publie, puis on répond « accusé différé »
		if it.Data.Name == "ping" {
			logger.InfoContext(r.Context(), "discord ping command", "correlation_id", correlationID)
			writeJSON(w, http.StatusOK, map[string]any{
				"type": 4,
				"data": map[string]string{"content": "pong"},
			})
			return
		}
		if it.userID() == "" || it.Data.Name == "" {
			logger.WarnContext(r.Context(), "commande incomplète", "correlation_id", correlationID)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "commande incomplète", "correlation_id": correlationID})
			return
		}

		// draw ne passe pas par discord-command : il va directement au topic des pixels, comme le chemin web
		if it.Data.Name == "draw" {
			handleDiscordDraw(w, r, it, correlationID)
			return
		}

		cmd := discordCommand{
			InteractionID: it.ID,
			ApplicationID: it.ApplicationID,
			Token:         it.Token,
			Command:       it.Data.Name,
			Options:       it.Data.Options,
			UserID:        it.userID(),
			GuildID:       it.GuildID,
			ChannelID:     it.ChannelID,
		}
		if it.Member != nil {
			cmd.Roles = it.Member.Roles
		}

		eventID := newID()
		// Discord impose 3 secondes : on garde de la marge pour la réponse.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := publishDiscord(ctx, cmd, eventID, correlationID); err != nil {
			logger.ErrorContext(r.Context(), "publication impossible", "correlation_id", correlationID, "event_id", eventID, "command", cmd.Command, "error", err.Error())
			// un statut d'erreur s'afficherait « L'application ne répond plus » : on le dit en clair
			discordReply(w, "Commande indisponible pour le moment, réessayez dans un instant.", true)
			return
		}

		logger.InfoContext(r.Context(), "discord.command accepté", "correlation_id", correlationID, "event_id", eventID, "command", cmd.Command, "user_id", cmd.UserID)
		writeJSON(w, http.StatusOK, deferredReply(cmd.Command))
	default:
		logger.WarnContext(r.Context(), "type d'interaction non géré", "correlation_id", correlationID, "type", it.Type)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "type non géré", "correlation_id": correlationID})
	}
}

// discordEpoch : 1er janvier 2015, origine des identifiants « snowflake » de Discord.
const discordEpoch = 1420070400000

// interactionAge donne l'âge d'une interaction d'après son identifiant (les 42 bits de poids fort sont l'heure en ms).
func interactionAge(id string, now time.Time) (time.Duration, bool) {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	created := time.UnixMilli(int64(n>>22) + discordEpoch)
	if created.After(now.Add(time.Minute)) { // identifiant farfelu
		return 0, false
	}
	if created.After(now) {
		return 0, true
	}
	return now.Sub(created), true
}
