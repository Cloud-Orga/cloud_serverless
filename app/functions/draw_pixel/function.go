package drawpixel

// Worker draw-pixel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const gridSize = 10000

// chunkSize : côté d'un chunk, en pixels. C'est un contrat avec le front (chunks 500 × 500, soit 20 × 20 chunks)
// et avec create_snapshot : le changer demande de prévenir les deux.
const chunkSize = 500

// chunkID donne le chunk d'un pixel, au format "cx_cy", l'origine 0_0 étant en haut à gauche.
// Le front écoute seulement les chunks qu'il affiche : il filtre sur ce champ.
func chunkID(x, y int) string {
	return fmt.Sprintf("%d_%d", x/chunkSize, y/chunkSize)
}

type pushEnvelope struct {
	Message struct {
		Data        []byte            `json:"data"`
		Attributes  map[string]string `json:"attributes"`
		MessageID   string            `json:"messageId"`
		PublishTime time.Time         `json:"publishTime"`
	} `json:"message"`
}

type drawEvent struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Color  int    `json:"color"` // numéro de la palette (config/palette.json), pas un code RGB
	UserID string `json:"user_id"`
	// Auteur affiché dans l'inspecteur : nom d'utilisateur et hash d'avatar Discord, facultatifs
	UserName   string `json:"user_name,omitempty"`
	UserAvatar string `json:"user_avatar,omitempty"`
}

var avatarHash = regexp.MustCompile(`^(a_)?[0-9a-f]{32}$`)

// author garde le nom et l'avatar seulement s'ils ont la forme de Discord : un auteur illisible n'empêche
// pas le pixel d'être écrit, il s'affiche comme un ancien pixel (sans nom). Les caractères invisibles ou de
// contrôle sont refusés : ils pourraient maquiller l'affichage du nom.
func author(evt drawEvent) (name, avatar string) {
	n := utf8.RuneCountInString(evt.UserName)
	if n >= 2 && n <= 32 && !strings.ContainsFunc(evt.UserName, func(r rune) bool { return unicode.Is(unicode.C, r) }) {
		name = evt.UserName
	}
	if avatarHash.MatchString(evt.UserAvatar) {
		avatar = evt.UserAvatar
	}
	return name, avatar
}

func init() {
	functions.HTTP("DrawPixel", handle)
}

func handle(w http.ResponseWriter, r *http.Request) {
	// 1. Méthode
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST uniquement", http.StatusMethodNotAllowed)
		return
	}

	// 2. Enveloppe Pub/Sub
	var env pushEnvelope
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		logger.Warn("enveloppe invalide", "error", err.Error())
		http.Error(w, "enveloppe invalide", http.StatusBadRequest)
		return
	}
	messageID := env.Message.MessageID
	correlationID := env.Message.Attributes["correlation_id"]

	// La trace commencée par le proxy continue ici : son contexte voyage dans les attributs du message
	// (Pub/Sub ne transmet pas les en-têtes HTTP du proxy). Sans contexte, une nouvelle trace commence.
	ctx := propagator.Extract(r.Context(), propagation.MapCarrier(env.Message.Attributes))
	ctx, span := tracer.Start(ctx, "pixel-events process", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "gcp_pubsub"),
			attribute.String("messaging.message.id", messageID),
			attribute.String("correlation.id", correlationID),
		))
	defer span.End()

	// 3. Contenu du message
	var evt drawEvent
	if err := json.Unmarshal(env.Message.Data, &evt); err != nil {
		inst.recordProcessed(ctx, outcomeInvalid)
		span.SetAttributes(attribute.String("pixel.outcome", outcomeInvalid))
		logger.WarnContext(ctx, "message illisible", "message_id", messageID, "correlation_id", correlationID, "error", err.Error())
		http.Error(w, "message illisible", http.StatusBadRequest)
		return
	}

	// 4. Validation : on ne fait pas confiance au message, même venant de nos proxys
	span.SetAttributes(attribute.Int("pixel.x", evt.X), attribute.Int("pixel.y", evt.Y), attribute.Int("pixel.color", evt.Color))
	if msg := validate(evt); msg != "" {
		inst.recordProcessed(ctx, outcomeInvalid)
		span.SetAttributes(attribute.String("pixel.outcome", outcomeInvalid))
		logger.WarnContext(ctx, "événement refusé", "message_id", messageID, "correlation_id", correlationID, "reason", msg)
		http.Error(w, msg, http.StatusBadRequest)
		return
	}

	// 5. Écriture : une panne de la base est temporaire, donc 500 (réessai utile)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	at := eventTime(env.Message.Attributes, env.Message.PublishTime)
	cfg, err := currentConfig(ctx)
	if err != nil {
		inst.recordProcessed(ctx, outcomeError)
		span.RecordError(err)
		span.SetStatus(codes.Error, "configuration illisible")
		logger.ErrorContext(ctx, "config/state illisible", "message_id", messageID, "correlation_id", correlationID, "error", err.Error())
		http.Error(w, "configuration illisible", http.StatusInternalServerError)
		return
	}
	if !at.After(cfg.ClearedAt) {
		// publié avant /admin clear (réessai tardif, rejeu de la file d'erreurs) : il ne doit pas réapparaître
		inst.recordProcessed(ctx, outcomeCleared)
		span.SetAttributes(attribute.String("pixel.outcome", outcomeCleared))
		logger.InfoContext(ctx, "pixel antérieur à l'effacement, ignoré", "message_id", messageID, "correlation_id", correlationID, "x", evt.X, "y", evt.Y)
		w.WriteHeader(http.StatusOK)
		return
	}
	started := time.Now()
	err = save(ctx, evt, at)
	inst.writeTime.Record(ctx, time.Since(started).Seconds())
	if errors.Is(err, errRateLimited) {
		// pas une panne : réessayer ne servirait à rien. On acquitte, le pixel est abandonné.
		inst.recordProcessed(ctx, outcomeRateLimited)
		span.SetAttributes(attribute.String("pixel.outcome", outcomeRateLimited))
		logger.WarnContext(ctx, "pixel abandonné : limite de débit", "message_id", messageID, "correlation_id", correlationID, "user_id", evt.UserID, "x", evt.X, "y", evt.Y)
		w.WriteHeader(http.StatusOK)
		return
	} else if err != nil {
		inst.recordProcessed(ctx, outcomeError)
		span.RecordError(err)
		span.SetStatus(codes.Error, "écriture impossible")
		logger.ErrorContext(ctx, "écriture impossible", "message_id", messageID, "correlation_id", correlationID, "error", err.Error())
		http.Error(w, "écriture impossible", http.StatusInternalServerError)
		return
	}

	// 6. Acquittement
	inst.recordProcessed(ctx, outcomeWritten)
	inst.recordQueueLatency(ctx, env.Message.PublishTime)
	span.SetAttributes(attribute.String("pixel.outcome", outcomeWritten))
	rememberAuthor(ctx, evt, at)
	logger.InfoContext(ctx, "pixel traité", "message_id", messageID, "correlation_id", correlationID, "user_id", evt.UserID, "x", evt.X, "y", evt.Y)
	w.WriteHeader(http.StatusOK)
}

// eventTime donne l'heure qui ordonne un message : celle de sa première publication.
//
// Un message rejoué depuis la file d'erreurs (scripts/replay_dlq.py) est publié à nouveau, donc avec une heure
// plus récente. S'il la gardait, il écraserait un pixel que quelqu'un a redessiné entre-temps. L'outil de rejeu
// recopie donc l'heure d'origine dans l'attribut original_publish_time, et le worker s'en sert.
// Une heure d'origine dans le futur est ignorée : un message ne peut pas se prétendre plus récent qu'il n'est.
func eventTime(attrs map[string]string, publishTime time.Time) time.Time {
	if v := attrs["original_publish_time"]; v != "" {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil && !t.After(publishTime) {
			return t
		}
	}
	return publishTime
}

func validate(evt drawEvent) string {
	if evt.X < 0 || evt.X >= gridSize || evt.Y < 0 || evt.Y >= gridSize {
		return "x et y doivent être des entiers entre 0 et 9999"
	}
	if !validColor(evt.Color) {
		return "color doit être un numéro de la palette"
	}
	if evt.UserID == "" {
		return "user_id manquant"
	}
	return ""
}

// save est une variable pour que les tests remplacent la vraie écriture (comme "publish" dans le proxy).
var save = saveFirestore
