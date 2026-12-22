// Package service kapselt die Betriebssystemintegration von VBXD.
//
// Die eigentliche Programmausführung liegt in vbxd; dieses Paket
// registriert, startet und stoppt nur den Dienst und reicht den
// Lebenszyklus an die Runtime weiter.
package service

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"vbxd"
)

// InstallOptions steuert die Dienstinstallation.
type InstallOptions struct {
	ExePath   string // Pfad der vbxd-Binary (leer = laufende Binary)
	StartType string // auto, manual, disabled, delayed
	User      string // Linux: Benutzer für den Dienst
}

// NormalizeStartType prüft und vereinheitlicht den Starttyp.
func NormalizeStartType(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto", "automatic":
		return "auto", nil
	case "manual", "demand":
		return "manual", nil
	case "disabled":
		return "disabled", nil
	case "delayed", "delayed-auto":
		return "delayed", nil
	default:
		return "", fmt.Errorf("unbekannter Starttyp %q (erwartet: auto, manual, disabled, delayed)", s)
	}
}

// resolveConfigPath ermittelt den Konfigurationspfad für den Dienststart. Der
// bei der Installation hinterlegte vollständige Pfad hat Vorrang vor der Suche
// im VBXD-Datenverzeichnis.
func resolveConfigPath(name, configPath string) (string, error) {
	if p := strings.TrimSpace(configPath); p != "" {
		return p, nil
	}
	if strings.TrimSpace(name) == "" {
		return "", errors.New("kein Dienstname und kein Konfigurationspfad angegeben")
	}
	return vbxd.ConfigPath(name), nil
}

// loadServiceConfig lädt die Konfiguration eines Dienstes.
func loadServiceConfig(name, configPath string) (*vbxd.Config, string, error) {
	path, err := resolveConfigPath(name, configPath)
	if err != nil {
		return nil, "", err
	}
	cfg, err := vbxd.LoadConfig(path)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

// executable liefert den Pfad der laufenden Binary.
func executable(opts InstallOptions) (string, error) {
	if strings.TrimSpace(opts.ExePath) != "" {
		return opts.ExePath, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return exe, nil
}
