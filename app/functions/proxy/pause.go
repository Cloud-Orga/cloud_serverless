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

	pauseMu         sync.Mutex
	pauseValue      bool
	pauseLoaded     bool
	pauseRefreshing bool
	pauseExpires    time.Time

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

// isPaused lit la pause hors du verrou : une seule requête rafraîchit le cache pendant que les autres
// gardent la dernière valeur. Sans aucune valeur connue (démarrage pendant une panne), elle renvoie
// une erreur plutôt que d'ignorer une pause en cours.
func isPaused(ctx context.Context) (bool, error) {
	pauseMu.Lock()
	now := pauseNow()
	if pauseLoaded && (now.Before(pauseExpires) || pauseRefreshing) {
		v := pauseValue
		pauseMu.Unlock()
		return v, nil
	}
	pauseRefreshing = true
	pauseMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	paused, err := readPaused(ctx)

	pauseMu.Lock()
	defer pauseMu.Unlock()
	pauseRefreshing = false
	if err != nil {
		logger.Warn("état de pause illisible", "error", err.Error())
		if !pauseLoaded {
			return false, err
		}
		pauseExpires = now.Add(pauseTTL)
		return pauseValue, nil
	}
	pauseValue, pauseLoaded, pauseExpires = paused, true, now.Add(pauseTTL)
	return paused, nil
}

func resetPauseCache() {
	pauseMu.Lock()
	defer pauseMu.Unlock()
	pauseValue, pauseLoaded, pauseRefreshing, pauseExpires = false, false, false, time.Time{}
}

func init() {
	if os.Getenv("GCP_PROJECT") == "" {
		return
	}
	// préchauffe le client Firestore : Discord n'accorde que 3 secondes à la première commande
	go func() { _, _ = isPaused(context.Background()) }()
}
