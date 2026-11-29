package admincmd

import (
	"context"
	"os"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	clientOnce sync.Once
	client     *firestore.Client
	clientErr  error
)

func getClient() (*firestore.Client, error) {
	clientOnce.Do(func() {
		client, clientErr = firestore.NewClient(context.Background(), os.Getenv("GCP_PROJECT"))
	})
	return client, clientErr
}

// firestoreState écrit dans config/state, le document que lisent les proxys, les workers et le front.
type firestoreState struct{ c *firestore.Client }

func (s firestoreState) ref() *firestore.DocumentRef {
	return s.c.Collection("config").Doc("state")
}

// SetPaused et SetCleared n'écrivent que si la commande est plus récente que la précédente du même type :
// Pub/Sub peut livrer un /admin pause réessayé après le /admin resume qui l'a suivi.
func (s firestoreState) SetPaused(ctx context.Context, paused bool, at time.Time) (bool, error) {
	return s.setIfNewer(ctx, s.ref(), "paused_at", at, map[string]any{"paused": paused, "paused_at": at})
}

// SetCleared enregistre l'heure de l'effacement : tout pixel plus ancien compte comme vide.
func (s firestoreState) SetCleared(ctx context.Context, at time.Time) (bool, error) {
	return s.setIfNewer(ctx, s.ref(), "cleared_at", at, map[string]any{"cleared_at": at})
}

// SetDefaultLimit fixe la limite de tous les utilisateurs sans surcharge.
func (s firestoreState) SetDefaultLimit(ctx context.Context, limit int, at time.Time) (bool, error) {
	return s.setIfNewer(ctx, s.ref(), "default_limit_at", at, map[string]any{"default_limit": limit, "default_limit_at": at})
}

// SetUserLimit fixe la surcharge d'un utilisateur. max est réécrit aussitôt pour que le front de cet utilisateur
// voie la nouvelle limite sans attendre son prochain pixel ; window et count appartiennent à draw-pixel.
func (s firestoreState) SetUserLimit(ctx context.Context, user string, limit int, at time.Time) (bool, error) {
	ref := s.c.Collection("ratelimits").Doc(user)
	return s.setIfNewer(ctx, ref, "limit_at", at, map[string]any{"limit": limit, "max": limit, "limit_at": at})
}

func (s firestoreState) setIfNewer(ctx context.Context, ref *firestore.DocumentRef, field string, at time.Time, data map[string]any) (bool, error) {
	applied := false
	err := s.c.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		applied = false
		snap, err := tx.Get(ref)
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		var last any
		if err == nil {
			last = snap.Data()[field]
		}
		if !newerThan(at, last) {
			return nil
		}
		applied = true
		return tx.Set(ref, data, firestore.MergeAll)
	})
	return applied, err
}

// newerThan dit si une commande publiée à at passe après la dernière valeur enregistrée (absente = oui).
// Une même commande rejouée (même heure) s'applique encore : le résultat est identique.
func newerThan(at time.Time, last any) bool {
	t, ok := last.(time.Time)
	return !ok || !t.After(at)
}
