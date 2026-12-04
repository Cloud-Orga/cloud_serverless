package proxy

import (
	"context"
	"net/http"
	"testing"
)

func TestAuteurPublieDepuisLeWeb(t *testing.T) {
	fauxDiscord(t, http.StatusOK, `{"id":"u42","username":"psyko","avatar":"abc123"}`)
	var got drawEvent
	publish = func(ctx context.Context, evt drawEvent, eventID, correlationID string) error {
		got = evt
		return nil
	}
	t.Cleanup(func() { publish = publishDraw })

	if rec := do(http.MethodPost, validBody, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("statut = %d", rec.Code)
	}
	if got.UserID != "u42" || got.UserName != "psyko" || got.UserAvatar != "abc123" {
		t.Errorf("événement = %+v, attendu l'auteur complet", got)
	}
}

func TestAuteurPublieDepuisDiscord(t *testing.T) {
	priv := newKey(t)
	var got drawEvent
	publish = func(ctx context.Context, evt drawEvent, eventID, correlationID string) error {
		got = evt
		return nil
	}
	t.Cleanup(func() { publish = publishDraw })

	body := `{"id":"i1","application_id":"app1","type":2,"token":"tok",
		"data":{"name":"draw","options":` + validOptions + `},
		"member":{"user":{"id":"u7","username":"alice","avatar":null},"roles":[]}}`
	serve(signedRequest(priv, body))
	if got.UserID != "u7" || got.UserName != "alice" || got.UserAvatar != "" {
		t.Errorf("événement = %+v", got)
	}
}
