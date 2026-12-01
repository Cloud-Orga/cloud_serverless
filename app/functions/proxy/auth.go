package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var discordAPI = "https://discord.com/api/v10"

var discordClient = &http.Client{Timeout: 2 * time.Second}

var errUnauthorized = errors.New("jeton Discord invalide")

// identity : l'utilisateur Discord du jeton. Name et Avatar sont affichés comme auteur des pixels.
type identity struct {
	ID     string
	Name   string // nom d'utilisateur, celui du @
	Avatar string // hash de l'avatar Discord, vide = avatar par défaut
}

// fetchIdentity interroge Discord. Ne pas l'appeler directement : discordIdentity garde le résultat en mémoire
// (un trait de pinceau envoie un pixel par requête, donc un appel à Discord par pixel sans cache).
func fetchIdentity(ctx context.Context, token string) (identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discordAPI+"/users/@me", nil)

	if err != nil {
		return identity{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := discordClient.Do(req)

	if err != nil {
		return identity{}, fmt.Errorf("discord injoignable: %w", err)
	}

	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return identity{}, errUnauthorized
	default:
		return identity{}, fmt.Errorf("discord: statut %d", resp.StatusCode)
	}

	var user struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Avatar   string `json:"avatar"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil || user.ID == "" {
		return identity{}, errors.New("réponse Discord illisible")
	}
	return identity{ID: user.ID, Name: user.Username, Avatar: user.Avatar}, nil
}
