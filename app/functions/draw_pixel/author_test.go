package drawpixel

import (
	"testing"
	"time"
)

const hash = "0123456789abcdef0123456789abcdef"

func TestAuteur(t *testing.T) {
	tests := []struct {
		name               string
		userName, avatar   string
		wantName, wantAvat any
	}{
		{"nom et avatar", "psyko", hash, "psyko", hash},
		{"avatar animé", "psyko", "a_" + hash, "psyko", "a_" + hash},
		{"avatar par défaut", "psyko", "", "psyko", nil},
		{"nom en lettres accentuées", "ÉlodieÉlodieÉlodieÉlodieÉlodie12", "", "ÉlodieÉlodieÉlodieÉlodieÉlodie12", nil},
		{"aucun auteur", "", "", nil, nil},
		{"nom trop court", "x", hash, nil, nil},
		{"nom trop long", "abcdefghijklmnopqrstuvwxyzabcdefg", hash, nil, nil},
		{"caractère invisible", "ps\u202eyko", hash, nil, nil},
		{"avatar invalide", "psyko", "../../evil", "psyko", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := pixelData(drawEvent{X: 1, Y: 2, Color: 3, UserID: "u1", UserName: tc.userName, UserAvatar: tc.avatar}, time.Now())
			if data["user_name"] != tc.wantName || data["user_avatar"] != tc.wantAvat {
				t.Errorf("user_name=%v user_avatar=%v, attendu %v / %v", data["user_name"], data["user_avatar"], tc.wantName, tc.wantAvat)
			}
		})
	}
}
