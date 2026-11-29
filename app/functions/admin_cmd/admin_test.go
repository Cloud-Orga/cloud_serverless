package admincmd

import (
	"encoding/json"
	"testing"
)

func TestParseAction(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    action
		wantErr bool
	}{
		{"pause", `[{"name":"pause","type":1}]`, action{Name: "pause"}, false},
		{"ratelimit d'un utilisateur", `[{"name":"ratelimit","type":1,"options":[{"name":"user","type":6,"value":"u7"},{"name":"limit","type":4,"value":5}]}]`,
			action{Name: "ratelimit", User: "u7", Limit: new(5)}, false},
		{"ratelimit global", `[{"name":"ratelimit","type":1,"options":[{"name":"limit","type":4,"value":30}]}]`,
			action{Name: "ratelimit", Limit: new(30)}, false},
		{"sans sous-commande", `[]`, action{}, true},
		{"options illisibles", `{}`, action{}, true},
		{"limit non entière", `[{"name":"ratelimit","options":[{"name":"limit","value":"x"}]}]`, action{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAction(json.RawMessage(tc.raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("erreur = %v, attendue : %v", err, tc.wantErr)
			}
			if got.Name != tc.want.Name || got.User != tc.want.User || !sameLimit(got.Limit, tc.want.Limit) {
				t.Errorf("parseAction = %+v, attendu %+v", got, tc.want)
			}
		})
	}
}

func sameLimit(a, b *int) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func TestIsAdmin(t *testing.T) {
	tests := []struct {
		name           string
		roles, allowed []string
		want           bool
	}{
		{"rôle admin", []string{"r1", "admin"}, []string{"admin"}, true},
		{"sans le rôle", []string{"r1"}, []string{"admin"}, false},
		{"message privé (aucun rôle)", nil, []string{"admin"}, false},
		{"aucun rôle configuré", []string{"admin"}, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAdmin(tc.roles, tc.allowed); got != tc.want {
				t.Errorf("isAdmin = %v, attendu %v", got, tc.want)
			}
		})
	}
}

func TestAdminRoles(t *testing.T) {
	t.Setenv("ADMIN_ROLE_IDS", " r1, ,r2 ")
	got := adminRoles()
	if len(got) != 2 || got[0] != "r1" || got[1] != "r2" {
		t.Errorf("adminRoles = %v, attendu [r1 r2]", got)
	}
}
