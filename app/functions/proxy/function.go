package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
)

const gridSize = 10000

// drawRequest : ce que le client envoie. Il n'y a pas de user_id : on ne fait pas confiance au corps.
type drawRequest struct {
	X     *int `json:"x"`
	Y     *int `json:"y"`
	Color *int `json:"color"` // numéro de la palette (config/palette.json), pas un code RGB
}

// drawEvent : le message publié pour le worker (le contrat avec l'équipe).
// Le user_id vient de Discord, jamais du corps de la requête.
type drawEvent struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Color  int    `json:"color"` // numéro de la palette
	UserID string `json:"user_id"`
	// Auteur affiché dans l'inspecteur du front ; vides pour un ancien proxy
	UserName   string `json:"user_name,omitempty"`
	UserAvatar string `json:"user_avatar,omitempty"`
}

func init() {
	functions.HTTP("Proxy", instrumented("Proxy", handle))
}

func handle(w http.ResponseWriter, r *http.Request) {
	// 1. Correlation
	correlationID := r.Header.Get("X-Correlation-Id")
	if correlationID == "" {
		correlationID = newID()
	}
	w.Header().Set("X-Correlation-Id", correlationID)

	// CORS : avant tout, pour que même les erreurs portent les en-têtes ; le préflight n'a pas de jeton
	setCORS(w, r)
	if r.Method == http.MethodOptions {
		handlePreflight(w, r)
		return
	}

	// 2. Method
	if r.Method != http.MethodPost {
		logger.WarnContext(r.Context(), "méthode refusée", "correlation_id", correlationID, "method", r.Method)
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST uniquement", "correlation_id": correlationID})
		return
	}
	// 3. Auth : le jeton Discord de l'utilisateur (la gateway déplace l'en-tête d'origine dans X-Forwarded-Authorization)
	token := bearerToken(r.Header.Get("X-Forwarded-Authorization"))
	if token == "" {
		logger.WarnContext(r.Context(), "authentification requise", "correlation_id", correlationID)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentification requise", "correlation_id": correlationID})
		return
	}

	authCtx, cancelAuth := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancelAuth()
	user, err := discordIdentity(authCtx, token)
	if err != nil {
		if errors.Is(err, errUnauthorized) {
			logger.WarnContext(r.Context(), "jeton invalide", "correlation_id", correlationID)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "jeton invalide", "correlation_id": correlationID})
		} else {
			logger.ErrorContext(r.Context(), "authentification impossible", "correlation_id", correlationID, "error", err.Error())
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentification indisponible", "correlation_id": correlationID})
		}
		return
	}

	// 4. Read the body
	var req drawRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.WarnContext(r.Context(), "JSON invalide", "correlation_id", correlationID)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON invalide", "correlation_id": correlationID})
		return
	}
	// 5. Validate the content
	if msg := validate(req); msg != "" {
		logger.WarnContext(r.Context(), "requête refusée", "correlation_id", correlationID, "reason", msg)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg, "correlation_id": correlationID})
		return
	}
	paused, err := isPaused(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "état de la toile indisponible", "correlation_id": correlationID})
		return
	}
	if paused {
		logger.Info("dessin refusé : pause", "correlation_id", correlationID, "user_id", user.ID)
		writeJSON(w, http.StatusLocked, map[string]string{"error": "dessin en pause", "correlation_id": correlationID})
		return
	}

	// 6. Publish
	eventID := newID()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	evt := drawEvent{X: *req.X, Y: *req.Y, Color: *req.Color, UserID: user.ID, UserName: user.Name, UserAvatar: user.Avatar}
	if err := publish(ctx, evt, eventID, correlationID); err != nil {
		logger.ErrorContext(r.Context(), "publication impossible", "correlation_id", correlationID, "event_id", eventID, "error", err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "file indisponible", "correlation_id": correlationID})
		return
	}

	logger.InfoContext(r.Context(), "pixel.draw accepté", "correlation_id", correlationID, "event_id", eventID, "user_id", user.ID, "x", evt.X, "y", evt.Y)
	writeJSON(w, http.StatusAccepted, map[string]string{"event_id": eventID, "correlation_id": correlationID})
}

func validate(req drawRequest) string {
	if req.X == nil || req.Y == nil || *req.X < 0 || *req.X >= gridSize || *req.Y < 0 || *req.Y >= gridSize {
		return "x et y doivent être des entiers entre 0 et 9999"
	}
	if req.Color == nil || !validColor(*req.Color) {
		return "color doit être un numéro de la palette"
	}
	return ""
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func bearerToken(header string) string {
	token, found := strings.CutPrefix(header, "Bearer ")
	if !found {
		return ""
	}
	return token
}
