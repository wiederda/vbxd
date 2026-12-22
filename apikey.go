package vbxd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"vbxd/logging"
)

// PrepareAPIKey ermittelt den API-Schlüssel aus der Konfiguration.
//
// Bei sec=false wird der Schlüssel aus der angegebenen Datei gelesen. Bei
// sec=true übernimmt die plattformspezifische Implementierung die DPAPI- und
// Registry-Verwaltung. initialized=true bedeutet, dass gerade die einmalige
// Schlüsselinitialisierung abgeschlossen wurde; der Aufrufer darf die
// VBB-Datei dann nicht ausführen.
func PrepareAPIKey(cfg *Config, log *logging.Logger) (initialized bool, err error) {
	if cfg == nil {
		return false, errors.New("keine Konfiguration")
	}
	auth := cfg.API.Authentication
	if !cfg.API.Enabled || !auth.Enabled {
		return false, nil
	}
	if !auth.Sec {
		if strings.TrimSpace(auth.Key) == "" {
			return false, errors.New("api.authentication.api_key fehlt")
		}
		data, err := os.ReadFile(auth.Key)
		if err != nil {
			return false, fmt.Errorf("API-Schlüsseldatei %s: %w", auth.Key, err)
		}
		key := strings.TrimSpace(string(data))
		if key == "" {
			return false, fmt.Errorf("API-Schlüsseldatei %s ist leer", auth.Key)
		}
		cfg.resolvedAPIKey = key
		return false, nil
	}
	return prepareProtectedAPIKey(cfg, log)
}
