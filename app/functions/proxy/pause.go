package proxy

// Pause globale posée par /admin pause : lue dans config/state et gardée pauseTTL en mémoire,
// pour ne pas ajouter une lecture Firestore à chaque pixel.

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
	pauseTTL = 5 * time.Second
	pauseNow = time.Now

	pauseMu      sync.Mutex
	pauseValue   bool
	pauseExpires time.Time

	// readPaused est une variable pour que les tests remplacent Firestore.
	readPaused = readPausedFirestore

	fsOnce   sync.Once
	fsClient *firestore.Client
	fsErr    error
)

func getFirestore() (*firestore.Client, error) {
	fsOnce.Do(func() {
		fsClient, fsErr = firestore.NewClient(context.Background(), os.Getenv("GCP_PROJECT"))
	})
	return fsClient, fsErr
}

func readPausedFirestore(ctx context.Context) (bool, error) {
	c, err := getFirestore()
	if err != nil {
		return false, err
	}
	snap, err := c.Collection("config").Doc("state").Get(ctx)
	if status.Code(err) == codes.NotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	paused, _ := snap.Data()["paused"].(bool)
	return paused, nil
}

// isPaused garde la dernière valeur connue si Firestore ne répond pas : une panne de lecture
// ne doit ni bloquer tout le monde, ni lever une pause en cours.
func isPaused(ctx context.Context) bool {
	pauseMu.Lock()
	defer pauseMu.Unlock()

	now := pauseNow()
	if now.Before(pauseExpires) {
		return pauseValue
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	paused, err := readPaused(ctx)
	if err != nil {
		logger.Warn("état de pause illisible, dernière valeur gardée", "error", err.Error())
	} else {
		pauseValue = paused
	}
	pauseExpires = now.Add(pauseTTL)
	return pauseValue
}

func resetPauseCache() {
	pauseMu.Lock()
	defer pauseMu.Unlock()
	pauseValue, pauseExpires = false, time.Time{}
}

func init() {
	if os.Getenv("GCP_PROJECT") == "" {
		return
	}
	// préchauffe le client Firestore : Discord n'accorde que 3 secondes à la première commande
	go isPaused(context.Background())
}
