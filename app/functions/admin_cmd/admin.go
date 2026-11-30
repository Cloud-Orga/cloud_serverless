package admincmd

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
)

// action : la sous-commande de /admin et ses options.
type action struct {
	Name  string
	User  string
	Limit *int
}

// option : une option Discord ; une sous-commande porte ses propres options.
type option struct {
	Name    string          `json:"name"`
	Value   json.RawMessage `json:"value"`
	Options []option        `json:"options"`
}

func parseAction(raw json.RawMessage) (action, error) {
	var opts []option
	if err := json.Unmarshal(raw, &opts); err != nil || len(opts) != 1 {
		return action{}, errors.New("sous-commande manquante")
	}
	a := action{Name: opts[0].Name}
	for _, o := range opts[0].Options {
		switch o.Name {
		case "user":
			if err := json.Unmarshal(o.Value, &a.User); err != nil {
				return action{}, errors.New("user invalide")
			}
		case "limit":
			var n int
			if err := json.Unmarshal(o.Value, &n); err != nil {
				return action{}, errors.New("limit doit être un entier")
			}
			a.Limit = &n
		}
	}
	return a, nil
}

// adminRoles lit ADMIN_ROLE_IDS (identifiants de rôles Discord séparés par des virgules).
func adminRoles() []string {
	var roles []string
	for _, r := range strings.Split(os.Getenv("ADMIN_ROLE_IDS"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			roles = append(roles, r)
		}
	}
	return roles
}

// isAdmin refuse par défaut : aucun rôle configuré, ou aucun rôle (message privé), veut dire « pas admin ».
func isAdmin(roles, allowed []string) bool {
	for _, r := range roles {
		if slices.Contains(allowed, r) {
			return true
		}
	}
	return false
}
