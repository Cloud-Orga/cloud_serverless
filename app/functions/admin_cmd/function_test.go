package admincmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var publishedAt = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type fakeState struct {
	paused    bool
	pausedAt  time.Time
	clearedAt time.Time
	err       error
}

func (f *fakeState) SetCleared(_ context.Context, at time.Time) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if f.clearedAt.After(at) {
		return false, nil
	}
	f.clearedAt = at
	return true, nil
}

func (f *fakeState) SetPaused(_ context.Context, paused bool, at time.Time) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if f.pausedAt.After(at) {
		return false, nil
	}
	f.paused, f.pausedAt = paused, at
	return true, nil
}

func adminCmd(sub string) adminCommand {
	return adminCommand{
		ApplicationID: "app", Token: "tok", Command: "admin", UserID: "u1", Roles: []string{"admin"},
		Options: json.RawMessage(`[{"name":"` + sub + `","type":1}]`),
	}
}

func testDeps(state *fakeState) deps {
	return deps{
		state:      state,
		adminRoles: []string{"admin"},
		reply:      func(context.Context, string, string, string) error { return nil },
		snapshot:   func(context.Context) error { return nil },
	}
}

func TestPauseEtReprise(t *testing.T) {
	state := &fakeState{}
	d := testDeps(state)

	msg, err := process(context.Background(), d, adminCmd("pause"), publishedAt)
	if err != nil || !state.paused || !strings.Contains(msg, "pause") {
		t.Fatalf("pause : msg=%q err=%v paused=%v", msg, err, state.paused)
	}
	msg, err = process(context.Background(), d, adminCmd("resume"), publishedAt.Add(time.Second))
	if err != nil || state.paused || msg != "Dessin repris." {
		t.Fatalf("resume : msg=%q err=%v paused=%v", msg, err, state.paused)
	}
}

func TestPauseReessayeeApresUneReprise(t *testing.T) {
	state := &fakeState{pausedAt: publishedAt.Add(time.Minute)}
	msg, err := process(context.Background(), testDeps(state), adminCmd("pause"), publishedAt)
	if err != nil || state.paused || !strings.Contains(msg, "ignorée") {
		t.Errorf("une pause plus ancienne que la dernière reprise doit être ignorée : msg=%q paused=%v", msg, state.paused)
	}
}

func TestNonAdminRefuse(t *testing.T) {
	state := &fakeState{}
	cmd := adminCmd("pause")
	cmd.Roles = []string{"membre"}
	msg, err := process(context.Background(), testDeps(state), cmd, publishedAt)
	if err != nil || state.paused || msg != "Commande réservée aux administrateurs." {
		t.Errorf("msg=%q err=%v paused=%v", msg, err, state.paused)
	}
}

func TestSousCommandeInconnue(t *testing.T) {
	msg, err := process(context.Background(), testDeps(&fakeState{}), adminCmd("dance"), publishedAt)
	if err != nil || !strings.Contains(msg, "inconnue") {
		t.Errorf("msg=%q err=%v", msg, err)
	}
}

// push construit la requête de Pub/Sub et appelle le handler avec les dépendances données.
func push(t *testing.T, d deps, cmd adminCommand, attempt int) *httptest.ResponseRecorder {
	t.Helper()
	orig := buildDeps
	buildDeps = func() (deps, error) { return d, nil }
	t.Cleanup(func() { buildDeps = orig })

	data, _ := json.Marshal(cmd)
	env := map[string]any{
		"message":         map[string]any{"data": data, "messageId": "m1", "publishTime": publishedAt},
		"deliveryAttempt": attempt,
	}
	body, _ := json.Marshal(env)
	rec := httptest.NewRecorder()
	handle(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
	return rec
}

func TestEchecReessayeAvantLaDerniereTentative(t *testing.T) {
	replies := 0
	d := testDeps(&fakeState{err: errors.New("firestore indisponible")})
	d.reply = func(context.Context, string, string, string) error { replies++; return nil }

	if rec := push(t, d, adminCmd("pause"), 1); rec.Code != http.StatusInternalServerError || replies != 0 {
		t.Errorf("statut=%d réponses=%d, attendu 500 sans réponse (Pub/Sub réessaie)", rec.Code, replies)
	}
}

func TestEchecPrevientALaDerniereTentative(t *testing.T) {
	var got string
	d := testDeps(&fakeState{err: errors.New("firestore indisponible")})
	d.reply = func(_ context.Context, _, _, content string) error { got = content; return nil }

	if rec := push(t, d, adminCmd("pause"), maxAttempts); rec.Code != http.StatusOK || !strings.Contains(got, "peut-être") {
		t.Errorf("statut=%d réponse=%q", rec.Code, got)
	}
}

func TestReponseImpossibleNeRejouePasLaCommande(t *testing.T) {
	d := testDeps(&fakeState{})
	d.reply = func(context.Context, string, string, string) error { return errors.New("discord indisponible") }

	if rec := push(t, d, adminCmd("pause"), 1); rec.Code != http.StatusOK {
		t.Errorf("statut = %d, attendu 200 : la pause est déjà appliquée", rec.Code)
	}
}

func TestReplyModifieLeMessageOriginal(t *testing.T) {
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		method, path, body = r.Method, r.URL.Path, string(b)
	}))
	defer srv.Close()
	discordAPI = srv.URL
	t.Cleanup(func() { discordAPI = "https://discord.com/api/v10" })

	if err := reply(context.Background(), "app", "tok", "Dessin repris."); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPatch || path != "/webhooks/app/tok/messages/@original" || !strings.Contains(body, "Dessin repris.") {
		t.Errorf("%s %s %s", method, path, body)
	}
}

func TestNewerThan(t *testing.T) {
	tests := []struct {
		name string
		last any
		want bool
	}{
		{"aucune valeur", nil, true},
		{"valeur plus ancienne", publishedAt.Add(-time.Second), true},
		{"même commande rejouée", publishedAt, true},
		{"commande plus récente déjà appliquée", publishedAt.Add(time.Second), false},
		{"champ d'un autre type", "hier", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := newerThan(publishedAt, tc.last); got != tc.want {
				t.Errorf("newerThan = %v, attendu %v", got, tc.want)
			}
		})
	}
}

func TestClearDeclencheUnSnapshot(t *testing.T) {
	state := &fakeState{}
	d := testDeps(state)
	snapshots := 0
	d.snapshot = func(context.Context) error { snapshots++; return nil }

	msg, err := process(context.Background(), d, adminCmd("clear"), publishedAt)
	if err != nil || msg != "Toile effacée." || !state.clearedAt.Equal(publishedAt) || snapshots != 1 {
		t.Errorf("msg=%q err=%v clearedAt=%v snapshots=%d", msg, err, state.clearedAt, snapshots)
	}
}

func TestClearSansSnapshotResteAppliquee(t *testing.T) {
	state := &fakeState{}
	d := testDeps(state)
	d.snapshot = func(context.Context) error { return errors.New("pubsub indisponible") }

	msg, err := process(context.Background(), d, adminCmd("clear"), publishedAt)
	if err != nil || state.clearedAt.IsZero() || !strings.Contains(msg, "prochain snapshot") {
		t.Errorf("msg=%q err=%v clearedAt=%v", msg, err, state.clearedAt)
	}
}

func TestClearReessayeApresUnEffacementPlusRecent(t *testing.T) {
	state := &fakeState{clearedAt: publishedAt.Add(time.Minute)}
	msg, _ := process(context.Background(), testDeps(state), adminCmd("clear"), publishedAt)
	if !strings.Contains(msg, "ignorée") || !state.clearedAt.Equal(publishedAt.Add(time.Minute)) {
		t.Errorf("msg=%q clearedAt=%v", msg, state.clearedAt)
	}
}

func TestClearRejoueeRedeclencheLeSnapshot(t *testing.T) {
	state := &fakeState{clearedAt: publishedAt}
	d := testDeps(state)
	snapshots := 0
	d.snapshot = func(context.Context) error { snapshots++; return nil }

	msg, err := process(context.Background(), d, adminCmd("clear"), publishedAt)
	if err != nil || msg != "Toile effacée." || snapshots != 1 {
		t.Errorf("msg=%q err=%v snapshots=%d : une même commande rejouée doit refaire le snapshot", msg, err, snapshots)
	}
}
