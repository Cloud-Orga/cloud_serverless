package drawpixel

// config/state (posé par admin-cmd), lu hors transaction et gardé configTTL en mémoire, comme les limites.

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type serverConfig struct {
	// ClearedAt : tout pixel publié avant compte comme effacé (/admin clear).
	ClearedAt time.Time
	// DefaultLimit : limite globale posée par /admin ratelimit sans utilisateur ; nil = RATE_LIMIT_PER_MINUTE.
	DefaultLimit *int
}

var (
	configTTL = 10 * time.Second
	configNow = time.Now

	configMu      sync.Mutex
	configValue   serverConfig
	configExpires time.Time

	// readConfig est une variable pour que les tests remplacent Firestore.
	readConfig = readConfigFirestore
)

func readConfigFirestore(ctx context.Context) (serverConfig, error) {
	c, err := getClient()
	if err != nil {
		return serverConfig{}, err
	}
	snap, err := c.Collection("config").Doc("state").Get(ctx)
	if status.Code(err) == codes.NotFound {
		return serverConfig{}, nil
	}
	if err != nil {
		return serverConfig{}, err
	}
	return parseConfig(snap.Data()), nil
}

func parseConfig(data map[string]any) serverConfig {
	var cfg serverConfig
	cfg.ClearedAt, _ = data["cleared_at"].(time.Time)
	switch n := data["default_limit"].(type) {
	case int64:
		limit := int(n)
		cfg.DefaultLimit = &limit
	case float64: // écrit à la main dans la console Firestore
		limit := int(n)
		cfg.DefaultLimit = &limit
	}
	return cfg
}

// currentConfig renvoie une erreur si config/state est illisible : le message sera réessayé.
func currentConfig(ctx context.Context) (serverConfig, error) {
	now := configNow()
	configMu.Lock()
	if now.Before(configExpires) {
		cfg := configValue
		configMu.Unlock()
		return cfg, nil
	}
	configMu.Unlock()

	cfg, err := readConfig(ctx)
	if err != nil {
		return serverConfig{}, err
	}
	configMu.Lock()
	configValue, configExpires = cfg, now.Add(configTTL)
	configMu.Unlock()
	return cfg, nil
}

func resetConfigCache() {
	configMu.Lock()
	defer configMu.Unlock()
	configValue, configExpires = serverConfig{}, time.Time{}
}
