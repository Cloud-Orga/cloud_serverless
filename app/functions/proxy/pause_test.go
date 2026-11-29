package proxy

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// fakePause remplace Firestore et l'horloge du cache le temps d'un test.
func fakePause(t *testing.T, read func(context.Context) (bool, error)) *time.Time {
	t.Helper()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	readPaused, pauseNow = read, func() time.Time { return now }
	resetPauseCache()
	t.Cleanup(func() {
		readPaused = func(context.Context) (bool, error) { return false, nil }
		pauseNow = time.Now
		resetPauseCache()
	})
	return &now
}

func TestPauseGardeeEnCache(t *testing.T) {
	reads := 0
	now := fakePause(t, func(context.Context) (bool, error) { reads++; return true, nil })

	for range 2 {
		if paused, err := isPaused(context.Background()); err != nil || !paused {
			t.Fatalf("paused=%v err=%v, attendu la pause", paused, err)
		}
	}
	if reads != 1 {
		t.Errorf("lectures = %d, attendu 1 tant que le cache est valide", reads)
	}
	*now = now.Add(pauseTTL)
	_, _ = isPaused(context.Background())
	if reads != 2 {
		t.Errorf("lectures = %d, attendu une relecture après pauseTTL", reads)
	}
}

func TestPauseGardeLaDerniereValeurSiFirestoreEchoue(t *testing.T) {
	fail := false
	now := fakePause(t, func(context.Context) (bool, error) {
		if fail {
			return false, errors.New("firestore indisponible")
		}
		return true, nil
	})

	_, _ = isPaused(context.Background())
	fail = true
	*now = now.Add(pauseTTL)
	if paused, err := isPaused(context.Background()); err != nil || !paused {
		t.Errorf("paused=%v err=%v : une panne de lecture ne doit pas lever la pause", paused, err)
	}
}

func TestPauseInconnueAuDemarrage(t *testing.T) {
	fakePause(t, func(context.Context) (bool, error) { return false, errors.New("firestore indisponible") })
	if _, err := isPaused(context.Background()); err == nil {
		t.Error("sans valeur connue, une panne doit être signalée plutôt qu'ignorer une pause")
	}
}

func TestDessinWebIndisponibleSiLaPauseEstIllisible(t *testing.T) {
	utilisateurConnecte(t)
	fakePause(t, func(context.Context) (bool, error) { return false, errors.New("firestore indisponible") })
	if rec := do(http.MethodPost, validBody, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("statut = %d, attendu 503", rec.Code)
	}
}

func TestDessinWebRefuseEnPause(t *testing.T) {
	utilisateurConnecte(t)
	fakePause(t, func(context.Context) (bool, error) { return true, nil })
	publish = func(ctx context.Context, evt drawEvent, eventID, correlationID string) error {
		t.Error("rien ne doit être publié pendant la pause")
		return nil
	}
	t.Cleanup(func() { publish = publishDraw })

	if rec := do(http.MethodPost, validBody, ""); rec.Code != http.StatusLocked {
		t.Errorf("statut = %d, attendu 423", rec.Code)
	}
}

func TestDrawDiscordRefuseEnPause(t *testing.T) {
	priv := newKey(t)
	fakePause(t, func(context.Context) (bool, error) { return true, nil })
	publish = func(ctx context.Context, evt drawEvent, eventID, correlationID string) error {
		t.Error("rien ne doit être publié pendant la pause")
		return nil
	}
	t.Cleanup(func() { publish = publishDraw })

	rec := serve(signedRequest(priv, drawBody(validOptions)))
	content, ephemeral, typ := drawReply(t, rec.Body.String())
	if typ != 4 || !ephemeral || content != "Le dessin est en pause." {
		t.Errorf("type=%d privé=%v contenu=%q", typ, ephemeral, content)
	}
}

func TestAccuseAdminPrive(t *testing.T) {
	if got := deferredReply("admin"); got["data"] == nil {
		t.Errorf("l'accusé d'une commande admin doit être privé : %v", got)
	}
	if got := deferredReply("get"); got["data"] != nil {
		t.Errorf("l'accusé de /get doit rester public : %v", got)
	}
}
