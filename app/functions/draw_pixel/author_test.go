package drawpixel

import (
	"testing"
	"time"
)

func TestAuteurEcritDansLePixel(t *testing.T) {
	evt := drawEvent{X: 1, Y: 2, Color: 3, UserID: "u1", UserName: "psyko", UserAvatar: "0123456789abcdef0123456789abcdef"}
	data := pixelData(evt, time.Now())
	if data["user_name"] != "psyko" || data["user_avatar"] != "0123456789abcdef0123456789abcdef" {
		t.Errorf("pixelData = %v", data)
	}
}

func TestAuteurIllisibleIgnore(t *testing.T) {
	for _, evt := range []drawEvent{
		{UserID: "u1"},
		{UserID: "u1", UserName: "x"},
		{UserID: "u1", UserName: "psyko", UserAvatar: "../../evil"},
	} {
		evt.X, evt.Y, evt.Color = 1, 2, 3
		data := pixelData(evt, time.Now())
		if evt.UserName == "psyko" {
			if data["user_name"] != "psyko" || data["user_avatar"] != nil {
				t.Errorf("avatar invalide : %v", data)
			}
			continue
		}
		if data["user_name"] != nil || data["user_avatar"] != nil {
			t.Errorf("%+v : aucun auteur attendu, obtenu %v", evt, data)
		}
	}
}
