package admincmd

// admin-cmd : exécute /admin (souscription discord-command-admin, filtre command = admin),
// puis répond dans Discord en remplaçant le message de l'accusé différé.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
)

// maxAttempts : voir dead_letter_policy dans messaging.tf. À la dernière tentative, on prévient l'admin.
const maxAttempts = 5

type pushEnvelope struct {
	Message struct {
		Data        []byte            `json:"data"`
		Attributes  map[string]string `json:"attributes"`
		MessageID   string            `json:"messageId"`
		PublishTime time.Time         `json:"publishTime"`
	} `json:"message"`
	DeliveryAttempt int `json:"deliveryAttempt"`
}

// adminCommand : l'événement discord.command publié par discord-proxy.
type adminCommand struct {
	ApplicationID string          `json:"application_id"`
	Token         string          `json:"token"` // ne jamais le journaliser
	Command       string          `json:"command"`
	Options       json.RawMessage `json:"options"`
	UserID        string          `json:"user_id"`
	Roles         []string        `json:"roles"`
}

type stateStore interface {
	SetPaused(ctx context.Context, paused bool, at time.Time) (bool, error)
	SetCleared(ctx context.Context, at time.Time) (bool, error)
	SetDefaultLimit(ctx context.Context, limit int, at time.Time) (bool, error)
	SetUserLimit(ctx context.Context, user string, limit int, at time.Time) (bool, error)
}

type deps struct {
	state      stateStore
	reply      func(ctx context.Context, appID, token, content string) error
	snapshot   func(ctx context.Context) error
	adminRoles []string
}

// buildDeps est une variable pour que les tests remplacent Firestore et Discord.
var buildDeps = func() (deps, error) {
	c, err := getClient()
	if err != nil {
		return deps{}, fmt.Errorf("client firestore: %w", err)
	}
	return deps{state: firestoreState{c}, reply: reply, snapshot: triggerSnapshot, adminRoles: adminRoles()}, nil
}

func init() {
	functions.HTTP("AdminCmd", handle)
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST uniquement", http.StatusMethodNotAllowed)
		return
	}

	var env pushEnvelope
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		logger.Warn("enveloppe invalide", "error", err.Error())
		http.Error(w, "enveloppe invalide", http.StatusBadRequest)
		return
	}
	messageID := env.Message.MessageID
	correlationID := env.Message.Attributes["correlation_id"]

	var cmd adminCommand
	if err := json.Unmarshal(env.Message.Data, &cmd); err != nil {
		logger.Warn("message illisible", "message_id", messageID, "correlation_id", correlationID, "error", err.Error())
		http.Error(w, "message illisible", http.StatusBadRequest)
		return
	}

	d, err := buildDeps()
	if err != nil {
		logger.Error("dépendances indisponibles", "message_id", messageID, "error", err.Error())
		http.Error(w, "dépendances indisponibles", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	content, err := process(ctx, d, cmd, env.Message.PublishTime)
	if err != nil {
		logger.Error("commande échouée", "message_id", messageID, "correlation_id", correlationID,
			"user_id", cmd.UserID, "attempt", env.DeliveryAttempt, "error", err.Error())
		if env.DeliveryAttempt < maxAttempts {
			http.Error(w, "commande échouée", http.StatusInternalServerError)
			return
		}
		content = "La commande n'a peut-être pas été appliquée. Vérifiez l'état de la toile avant de réessayer."
	}
	// l'action est faite : une réponse impossible ne doit pas la rejouer
	if err := d.reply(ctx, cmd.ApplicationID, cmd.Token, content); err != nil {
		logger.Error("réponse Discord impossible", "message_id", messageID, "correlation_id", correlationID, "error", err.Error())
	}
	logger.Info("commande admin traitée", "message_id", messageID, "correlation_id", correlationID, "user_id", cmd.UserID, "options", string(cmd.Options))
	w.WriteHeader(http.StatusOK)
}

// process exécute la commande et renvoie le message à afficher. Une erreur veut dire « réessayer ».
func process(ctx context.Context, d deps, cmd adminCommand, at time.Time) (string, error) {
	if !isAdmin(cmd.Roles, d.adminRoles) {
		logger.Warn("commande admin refusée", "user_id", cmd.UserID)
		return "Commande réservée aux administrateurs.", nil
	}
	a, err := parseAction(cmd.Options)
	if err != nil {
		return "Commande invalide : " + err.Error() + ".", nil
	}

	switch a.Name {
	case "pause", "resume":
		paused := a.Name == "pause"
		applied, err := d.state.SetPaused(ctx, paused, at)
		if err != nil {
			return "", fmt.Errorf("%s: %w", a.Name, err)
		}
		if !applied {
			return "Commande ignorée : une pause ou une reprise plus récente a déjà été appliquée.", nil
		}
		if paused {
			return "Dessin en pause. `/admin resume` pour reprendre.", nil
		}
		return "Dessin repris.", nil
	case "clear":
		applied, err := d.state.SetCleared(ctx, at)
		if err != nil {
			return "", fmt.Errorf("clear: %w", err)
		}
		if !applied {
			return "Commande ignorée : un effacement plus récent a déjà été appliqué.", nil
		}
		if err := d.snapshot(ctx); err != nil {
			logger.Warn("snapshot non déclenché après l'effacement", "error", err.Error())
			return "Toile effacée. L'image de /get sera vide au prochain snapshot (5 minutes au plus).", nil
		}
		return "Toile effacée.", nil
	case "ratelimit":
		return setLimit(ctx, d, a, at)
	default:
		return "Sous-commande inconnue : " + a.Name + ".", nil
	}
}

// unlimitedFrom : même seuil que draw-pixel, au-delà duquel les pixels ne sont plus comptés.
const unlimitedFrom = 20000

// setLimit : avec user, la limite de cet utilisateur ; sans, la limite globale.
func setLimit(ctx context.Context, d deps, a action, at time.Time) (string, error) {
	if a.Limit == nil || *a.Limit < 0 {
		return "Commande invalide : limit doit être un entier positif ou nul.", nil
	}
	limit := *a.Limit

	var applied bool
	var err error
	who := "Limite par défaut"
	if a.User != "" {
		applied, err = d.state.SetUserLimit(ctx, a.User, limit, at)
		who = "Limite de <@" + a.User + ">"
	} else {
		applied, err = d.state.SetDefaultLimit(ctx, limit, at)
	}
	if err != nil {
		return "", fmt.Errorf("ratelimit: %w", err)
	}
	if !applied {
		return "Commande ignorée : une limite plus récente a déjà été appliquée.", nil
	}
	return fmt.Sprintf("%s : %s. Prise en compte en moins de 10 secondes.", who, describeLimit(limit)), nil
}

func describeLimit(limit int) string {
	switch {
	case limit == 0:
		return "dessin bloqué"
	case limit >= unlimitedFrom:
		return "illimitée"
	default:
		return fmt.Sprintf("%d pixels par minute", limit)
	}
}
