package getpixel

// Heure du dernier /admin clear (config/state.cleared_at), gardée clearedTTL en mémoire.

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	clearedTTL = 10 * time.Second
	clearedNow = time.Now

	clearedMu      sync.Mutex
	clearedValue   time.Time
	clearedExpires time.Time

	// readCleared est une variable pour que les tests remplacent Firestore.
	readCleared = readClearedFirestore
)

func readClearedFirestore(ctx context.Context) (time.Time, error) {
	c, err := getClient()
	if err != nil {
		return time.Time{}, err
	}
	snap, err := c.Collection("config").Doc("state").Get(ctx)
	if status.Code(err) == codes.NotFound {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	t, _ := snap.Data()["cleared_at"].(time.Time)
	return t, nil
}

func clearedAt(ctx context.Context) (time.Time, error) {
	now := clearedNow()
	clearedMu.Lock()
	if now.Before(clearedExpires) {
		t := clearedValue
		clearedMu.Unlock()
		return t, nil
	}
	clearedMu.Unlock()

	t, err := readCleared(ctx)
	if err != nil {
		return time.Time{}, err
	}
	clearedMu.Lock()
	clearedValue, clearedExpires = t, now.Add(clearedTTL)
	clearedMu.Unlock()
	return t, nil
}

func resetClearedCache() {
	clearedMu.Lock()
	defer clearedMu.Unlock()
	clearedValue, clearedExpires = time.Time{}, time.Time{}
}
