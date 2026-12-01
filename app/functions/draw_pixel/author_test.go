package drawpixel

import (
	"context"
	"errors"
	"testing"
	"time"
)

const hash = "0123456789abcdef0123456789abcdef"

func TestAuteur(t *testing.T) {
	tests := []struct {
		name                 string
		userName, avatar     string
		wantName, wantAvatar string
	}{
		{"nom et avatar", "psyko", hash, "psyko", hash},
		{"avatar animé", "psyko", "a_" + hash, "psyko", "a_" + hash},
		{"avatar par défaut", "psyko", "", "psyko", ""},
		{"nom en lettres accentuées", "ÉlodieÉlodieÉlodieÉlodieÉlodie12", "", "ÉlodieÉlodieÉlodieÉlodieÉlodie12", ""},
		{"aucun auteur", "", "", "", ""},
		{"nom trop court", "x", hash, "", hash},
		{"nom trop long", "abcdefghijklmnopqrstuvwxyzabcdefg", hash, "", hash},
		{"caractère invisible", "ps\u202eyko", hash, "", hash},
		{"avatar invalide", "psyko", "../../evil", "psyko", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, avatar := author(drawEvent{UserID: "u1", UserName: tc.userName, UserAvatar: tc.avatar})
			if name != tc.wantName || avatar != tc.wantAvatar {
				t.Errorf("author = %q, %q ; attendu %q, %q", name, avatar, tc.wantName, tc.wantAvatar)
			}
		})
	}
}

func TestLePixelNeContientPasLAuteur(t *testing.T) {
	data := pixelData(drawEvent{X: 1, Y: 2, Color: 3, UserID: "u1", UserName: "psyko", UserAvatar: hash}, time.Now())
	if _, ok := data["user_name"]; ok {
		t.Errorf("le pixel ne doit pas porter le nom (téléchargé avec chaque zone) : %v", data)
	}
}

// fakeAuthors remplace l'écriture de users/{id} et compte les appels.
func fakeAuthors(t *testing.T, err error) *[]string {
	t.Helper()
	var writes []string
	orig, origNow := writeAuthor, authorNow
	writeAuthor = func(_ context.Context, id, name, avatar string, _ time.Time) error {
		writes = append(writes, id+":"+name+":"+avatar)
		return err
	}
	resetAuthors()
	t.Cleanup(func() {
		writeAuthor, authorNow = orig, origNow
		resetAuthors()
	})
	return &writes
}

func TestAuteurEcritSeulementQuandIlChange(t *testing.T) {
	writes := fakeAuthors(t, nil)
	evt := drawEvent{UserID: "u1", UserName: "psyko", UserAvatar: hash}
	for range 3 {
		rememberAuthor(context.Background(), evt, time.Now())
	}
	evt.UserName = "psyko2"
	rememberAuthor(context.Background(), evt, time.Now())
	if len(*writes) != 2 {
		t.Errorf("écritures = %v, attendu une au premier pixel et une au changement de nom", *writes)
	}
}

func TestAuteurReecritApresLeTTL(t *testing.T) {
	writes := fakeAuthors(t, nil)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	authorNow = func() time.Time { return now }
	evt := drawEvent{UserID: "u1", UserName: "psyko"}
	rememberAuthor(context.Background(), evt, now)
	now = now.Add(authorTTL)
	rememberAuthor(context.Background(), evt, now)
	if len(*writes) != 2 {
		t.Errorf("écritures = %d, attendu une réécriture après authorTTL (une autre instance a pu changer le nom)", len(*writes))
	}
}

func TestAuteurSansNomNonEcrit(t *testing.T) {
	writes := fakeAuthors(t, nil)
	rememberAuthor(context.Background(), drawEvent{UserID: "u1"}, time.Now())
	if len(*writes) != 0 {
		t.Errorf("écritures = %v", *writes)
	}
}

func TestAuteurReessayeApresUnEchec(t *testing.T) {
	writes := fakeAuthors(t, errors.New("firestore indisponible"))
	evt := drawEvent{UserID: "u1", UserName: "psyko"}
	rememberAuthor(context.Background(), evt, time.Now())
	rememberAuthor(context.Background(), evt, time.Now())
	if len(*writes) != 2 {
		t.Errorf("écritures = %d, attendu un nouvel essai au pixel suivant après un échec", len(*writes))
	}
}
