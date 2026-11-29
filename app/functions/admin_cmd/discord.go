package admincmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// discordAPI est une variable pour que les tests visent un faux serveur.
var discordAPI = "https://discord.com/api/v10"

var httpClient = &http.Client{Timeout: 10 * time.Second}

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
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		// l'URL contient le jeton : seule la cause réseau est renvoyée
		if ue, ok := err.(*url.Error); ok {
			return fmt.Errorf("discord injoignable: %s", ue.Err)
		}
		return fmt.Errorf("discord injoignable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("discord a répondu %d: %s", resp.StatusCode, detail)
	}
	return nil
}
