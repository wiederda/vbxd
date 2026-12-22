package vbxd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vbxd/logging"
)

// Startup lädt die Konfiguration für einen Dienststart und initialisiert die
// Protokollierung so früh wie möglich. Der Logger wird auch dann geliefert,
// wenn die Konfiguration ungültig ist, damit der Startfehler nachvollziehbar
// protokolliert werden kann. Der Aufrufer muss ihn schließen.
//
// Reihenfolge: Konfiguration lesen, Logkonfiguration ermitteln, Logger
// öffnen, Signaturschlüssel und übrige Regeln prüfen. Die eigentliche
// Validierung bleibt unverändert; sie wird lediglich nach der
// Loggerinitialisierung ausgeführt.
func Startup(configPath string) (*Config, *logging.Logger, error) {
	cfg, decodeErr := decodeConfig(configPath)
	if decodeErr != nil {
		log := fallbackLogger(configPath)
		err := fmt.Errorf("Konfiguration %s konnte nicht geladen werden: %w", configPath, decodeErr)
		log.Criticalf("%v", err)
		log.EventServiceStartFailed(err)
		return nil, log, err
	}

	log, logErr := cfg.NewLogger()
	if logErr != nil {
		// Die konfigurierte Logdatei bzw. der Log-Level ist unbrauchbar. Der
		// Ersatzlogger schreibt in das Standard-Logverzeichnis, damit die
		// Ursache nicht nur im Dienstmanager sichtbar wird.
		fb := fallbackLogger(configPath)
		err := fmt.Errorf("Logging-Konfiguration fehlerhaft: %w", logErr)
		fb.Criticalf("%v", err)
		fb.EventServiceStartFailed(err)
		return nil, fb, err
	}

	if err := cfg.Validate(); err != nil {
		err = fmt.Errorf("Konfiguration %s: %w", configPath, err)
		log.Criticalf("%v", err)
		log.EventServiceStartFailed(err)
		return nil, log, err
	}
	return cfg, log, nil
}

// fallbackLogger erstellt einen Logger für Fälle, in denen die reguläre
// Logkonfiguration nicht verwendbar ist. Name, Level und Rotation werden aus
// der Datei übernommen, soweit sie lesbar sind; die Logdatei liegt immer unter
// dem Standard-Logverzeichnis. So entsteht auch bei fehlerhafter oder
// fehlender Konfiguration eine aussagekräftige Logdatei.
func fallbackLogger(configPath string) *logging.Logger {
	serviceName := normalizeName(strings.TrimSuffix(filepath.Base(configPath), filepath.Ext(configPath)))
	o := logging.Options{
		Level:   "info",
		Service: serviceName,
	}

	var partial struct {
		Name string     `json:"name"`
		Log  *LogConfig `json:"log"`
	}
	if raw, err := os.ReadFile(configPath); err == nil {
		if json.Unmarshal(raw, &partial) == nil {
			if strings.TrimSpace(partial.Name) != "" {
				o.Service = strings.TrimSpace(partial.Name)
			}
			if partial.Log != nil {
				o.Rotation = partial.Log.Rotation
				if v := strings.TrimSpace(partial.Log.Level); v != "" {
					o.Level = v
				}
			}
		}
	}

	invalidLevel := ""
	if _, err := logging.ParseLevel(o.Level); err != nil {
		invalidLevel = o.Level
		o.Level = "info"
	}
	invalidRotation := ""
	if err := o.Rotation.Validate(); err != nil {
		invalidRotation = err.Error()
		o.Rotation = logging.Rotation{}
	}
	o.File = filepath.Join(Home(), "logs", normalizeName(o.Service)+".log")

	log, err := logging.New(o)
	if err != nil {
		return nil
	}
	if invalidLevel != "" {
		log.Errorf("Logging-Konfiguration: unbekannter Log-Level %q; verwende info", invalidLevel)
	}
	if invalidRotation != "" {
		log.Errorf("Logging-Konfiguration: Rotation nicht verwendbar (%s); Rotation deaktiviert", invalidRotation)
	}
	return log
}
