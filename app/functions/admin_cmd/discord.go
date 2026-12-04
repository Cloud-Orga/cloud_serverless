package admincmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// discordAPI est une variable pour que les tests visent un faux serveur.
var discordAPI = "https://discord.com/api/v10"

var httpClient = &http.Client{Timeout: 10 * time.Second}

// replyAttempts : un échec passager de Discord (réseau, 429, 5xx) est réessayé ici, pas par Pub/Sub : une commande
// livrée de nouveau après une commande plus récente répondrait « ignorée » alors qu'elle a été appliquée.
const replyAttempts = 3

// replyBackoff et maxRetryAfter sont des variables pour que les tests n'attendent pas.
var (
	replyBackoff  = 500 * time.Millisecond
	maxRetryAfter = 5 * time.Second
)

// reply remplace le message « réfléchit… » de l'accusé différé, avec le jeton de l'interaction.
func reply(ctx context.Context, appID, token, content string) error {
	if appID == "" || token == "" {
		return fmt.Errorf("application_id ou jeton d'interaction manquant")
	}
	endpoint := fmt.Sprintf("%s/webhooks/%s/%s/messages/@original", discordAPI, url.PathEscape(appID), url.PathEscape(token))
	body, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		wait, err := patchOnce(ctx, endpoint, body)
		if err == nil || wait < 0 || attempt == replyAttempts {
			return err
		}
		if wait == 0 {
			wait = replyBackoff * time.Duration(attempt)
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}

// patchOnce fait une tentative. wait < 0 : erreur définitive (4xx) ; sinon le délai à respecter avant de
// réessayer (0 = au choix de l'appelant).
func patchOnce(ctx context.Context, endpoint string, body []byte) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewReader(body))
	if err != nil {
		return -1, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		// l'URL contient le jeton : seule la cause réseau est renvoyée
		if ue, ok := err.(*url.Error); ok {
			return 0, fmt.Errorf("discord injoignable: %s", ue.Err)
		}
		return 0, fmt.Errorf("discord injoignable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return 0, nil
	}
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	err = fmt.Errorf("discord a répondu %d: %s", resp.StatusCode, detail)
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		secs, _ := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
		return min(time.Duration(secs*float64(time.Second)), maxRetryAfter), err
	case resp.StatusCode >= 500:
		return 0, err
	default:
		return -1, err // jeton expiré, message supprimé : réessayer n'y changera rien
	}
}
