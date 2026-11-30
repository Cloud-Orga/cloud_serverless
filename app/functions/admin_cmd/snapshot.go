package admincmd

import (
	"context"
	"os"
	"sync"

	"cloud.google.com/go/pubsub/v2"
)

var (
	pubMu     sync.Mutex
	publisher *pubsub.Publisher
)

// getPublisher ne garde le client qu'en cas de succès : une erreur passagère est retentée au prochain appel.
func getPublisher() (*pubsub.Publisher, error) {
	pubMu.Lock()
	defer pubMu.Unlock()
	if publisher != nil {
		return publisher, nil
	}
	c, err := pubsub.NewClient(context.Background(), os.Getenv("GCP_PROJECT"))
	if err != nil {
		return nil, err
	}
	publisher = c.Publisher(os.Getenv("SNAPSHOT_TOPIC"))
	return publisher, nil
}

// triggerSnapshot demande un passage de create-snapshot tout de suite, sans attendre le planificateur :
// après un effacement, /get doit montrer une grille vide.
func triggerSnapshot(ctx context.Context) error {
	p, err := getPublisher()
	if err != nil {
		return err
	}
	_, err = p.Publish(ctx, &pubsub.Message{Data: []byte("{}")}).Get(ctx)
	return err
}
