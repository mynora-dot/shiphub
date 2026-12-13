package storage

import (
	"fmt"

	"shiphub/internal/config"
)

func Resolve(cfg *config.Config, explicit string, app config.App, size int64) (string, error) {
	name := app.Storage
	if explicit != "" {
		name = explicit
	}
	if name == "" {
		name = "local"
	}
	if !cfg.StorageProviders[name].Enabled {
		return "", fmt.Errorf("storage provider %q is not configured or disabled", name)
	}
	threshold := cfg.StoragePolicy.AutoOSSThresholdMB
	if app.AutoOSSThresholdMB != nil {
		threshold = *app.AutoOSSThresholdMB
	}
	if name == "local" && threshold > 0 && size > threshold*config.MiB {
		if fallback := cfg.StoragePolicy.DefaultLargeStorage; cfg.StorageProviders[fallback].Enabled {
			name = fallback
		}
	}
	return name, nil
}
