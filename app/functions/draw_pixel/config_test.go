package drawpixel

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func fakeConfig(t *testing.T, cfg serverConfig, err error) *int {
	t.Helper()
	reads := 0
	orig := readConfig
	readConfig = func(context.Context) (serverConfig, error) { reads++; return cfg, err }
	resetConfigCache()
	t.Cleanup(func() {
		readConfig = orig
		resetConfigCache()
	})
	return &reads
}

func TestPixelAnterieurALEffacementIgnore(t *testing.T) {
	published := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fakeConfig(t, serverConfig{ClearedAt: published.Add(time.Second)}, nil)
	saved := remplacerSave(t, nil)

	rec := send(http.MethodPost, envelope(t, eventData(t, validEvent), published))
	if rec.Code != http.StatusOK || saved.calls != 0 {
		t.Errorf("statut=%d écritures=%d, attendu 200 sans écriture", rec.Code, saved.calls)
	}
}

func TestPixelPosterieurALEffacementEcrit(t *testing.T) {
	published := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fakeConfig(t, serverConfig{ClearedAt: published.Add(-time.Second)}, nil)
	saved := remplacerSave(t, nil)

	if rec := send(http.MethodPost, envelope(t, eventData(t, validEvent), published)); rec.Code != http.StatusOK || saved.calls != 1 {
		t.Errorf("statut=%d écritures=%d", rec.Code, saved.calls)
	}
}

func TestConfigIllisibleReessaye(t *testing.T) {
	fakeConfig(t, serverConfig{}, errors.New("firestore indisponible"))
	saved := remplacerSave(t, nil)

	rec := send(http.MethodPost, envelope(t, eventData(t, validEvent), time.Now()))
	if rec.Code != http.StatusInternalServerError || saved.calls != 0 {
		t.Errorf("statut=%d écritures=%d, attendu 500 (Pub/Sub réessaie)", rec.Code, saved.calls)
	}
}

func TestConfigGardeeEnCache(t *testing.T) {
	reads := fakeConfig(t, serverConfig{}, nil)
	for range 3 {
		if _, err := currentConfig(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if *reads != 1 {
		t.Errorf("lectures = %d, attendu 1 pendant configTTL", *reads)
	}
}

func TestPixelPublieALHeureDeLEffacementIgnore(t *testing.T) {
	published := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fakeConfig(t, serverConfig{ClearedAt: published}, nil)
	saved := remplacerSave(t, nil)

	if rec := send(http.MethodPost, envelope(t, eventData(t, validEvent), published)); rec.Code != http.StatusOK || saved.calls != 0 {
		t.Errorf("statut=%d écritures=%d, attendu ignoré (comme les lecteurs, qui filtrent updated_at > cleared_at)", rec.Code, saved.calls)
	}
}

func TestLimiteGlobale(t *testing.T) {
	t.Setenv("RATE_LIMIT_PER_MINUTE", "20")
	if got := defaultLimit(serverConfig{}); got != 20 {
		t.Errorf("sans limite globale : %d, attendu RATE_LIMIT_PER_MINUTE (20)", got)
	}
	thirty, negative := 30, -5
	if got := defaultLimit(serverConfig{DefaultLimit: &thirty}); got != 30 {
		t.Errorf("limite globale 30 : %d", got)
	}
	if got := defaultLimit(serverConfig{DefaultLimit: &negative}); got != 0 {
		t.Errorf("limite globale négative : %d, attendu 0", got)
	}
}
