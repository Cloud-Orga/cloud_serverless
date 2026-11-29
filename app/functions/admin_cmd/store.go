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

// SetPaused n'écrit que si la commande est plus récente que la dernière pause ou reprise :
// Pub/Sub peut livrer un /admin pause réessayé après le /admin resume qui l'a suivi.
func (s firestoreState) SetPaused(ctx context.Context, paused bool, by string, at time.Time) (bool, error) {
	applied := false
	err := s.c.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		applied = false
		snap, err := tx.Get(s.ref())
		if err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		if err == nil {
			if last, ok := snap.Data()["paused_at"].(time.Time); ok && last.After(at) {
				return nil
			}
		}
		applied = true
		return tx.Set(s.ref(), map[string]any{"paused": paused, "paused_at": at, "paused_by": by}, firestore.MergeAll)
	})
	return applied, err
}
