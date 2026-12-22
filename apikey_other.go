//go:build !windows

package vbxd

import (
	"errors"

	"vbxd/logging"
)

func prepareProtectedAPIKey(*Config, *logging.Logger) (bool, error) {
	return false, errors.New("api.authentication.sec=true wird nur unter Windows unterstützt")
}

// ApproveAPIKey ist unter Nicht-Windows-Plattformen nicht verfügbar.
func ApproveAPIKey(*Config) (string, error) {
	return "", errors.New("die API-Schlüsselinitialisierung mit DPAPI wird nur unter Windows unterstützt")
}

// APIKeyInitializationStatus ist unter Nicht-Windows-Plattformen nicht
// verfügbar.
func APIKeyInitializationStatus(*Config) (string, error) {
	return "", errors.New("die API-Schlüsselverwaltung wird nur unter Windows unterstützt")
}
