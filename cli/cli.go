// Package cli enthält die gemeinsamen Befehlsbausteine von VBXD.
//
// Das Paket kennt weder die Betriebssystemintegration (vbxd/service) noch die
// HTTP-Serverimplementierung (vbxd/api). Dadurch bleibt es ohne direkte
// Abhängigkeit zu beiden Bereichen verwendbar.
package cli

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"vbxd"
)

// Flags sind die gemeinsamen Kommandozeilenoptionen.
type Flags struct {
	Exe      string
	LogLevel string
	LogFile  string
	Purge    bool
}

// ParseFlags trennt Positionen und Optionen. Unbekannte Optionen sind ein
// Fehler; ein stilles Ignorieren wäre für Installationsbefehle zu riskant.
func ParseFlags(args []string) ([]string, Flags, error) {
	var f Flags
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		key := strings.TrimLeft(a, "-")
		value := ""
		if idx := strings.IndexByte(key, '='); idx >= 0 {
			key, value = key[:idx], key[idx+1:]
		}
		needValue := func() (string, error) {
			if value != "" {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("Option --%s benötigt einen Wert", key)
			}
			i++
			return args[i], nil
		}
		var err error
		switch key {
		case "exe":
			f.Exe, err = needValue()
		case "log-level":
			f.LogLevel, err = needValue()
		case "log-file":
			f.LogFile, err = needValue()
		case "purge":
			f.Purge = true
		default:
			err = fmt.Errorf("unbekannte Option --%s", key)
		}
		if err != nil {
			return nil, f, err
		}
	}
	return pos, f, nil
}

// PrepareInstall lädt und ergänzt die Konfiguration für 'service install'.
// Der zurückgegebene Pfad ist absolut.
func PrepareInstall(configArg string, f Flags) (*vbxd.Config, string, error) {
	configPath, err := filepath.Abs(configArg)
	if err != nil {
		return nil, "", err
	}
	if !strings.EqualFold(filepath.Ext(configPath), ".json") {
		return nil, "", fmt.Errorf("erwartet eine JSON-Konfigurationsdatei: %s", configArg)
	}
	cfg, err := vbxd.LoadConfig(configPath)
	if err != nil {
		return nil, "", err
	}
	if cfg.Name == "" {
		return nil, "", fmt.Errorf("name fehlt in der Dienstkonfiguration")
	}
	if cfg.DisplayName == "" {
		cfg.DisplayName = cfg.Name
	}
	if f.LogLevel != "" {
		cfg.Log.Level = f.LogLevel
	}
	if f.LogFile != "" {
		cfg.Log.File = f.LogFile
	}
	if cfg.Log.File == "" {
		cfg.Log.File = filepath.Join(vbxd.Home(), "logs", cfg.Name+".log")
	}
	if err := cfg.Validate(); err != nil {
		return nil, "", err
	}
	return cfg, configPath, nil
}

// LoadConfigFile lädt eine Konfigurationsdatei anhand eines Pfads.
func LoadConfigFile(configArg string) (*vbxd.Config, string, error) {
	configPath := strings.TrimSpace(configArg)
	if configPath == "" {
		return nil, "", fmt.Errorf("kein Konfigurationspfad angegeben")
	}
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, "", err
	}
	cfg, err := vbxd.LoadConfig(abs)
	if err != nil {
		return nil, "", err
	}
	return cfg, abs, nil
}

// APIKeyDispatch führt 'apikey approve|status' aus.
func APIKeyDispatch(args []string, usage func()) error {
	if len(args) == 0 {
		usage()
	}
	action := args[0]
	pos, _, err := ParseFlags(args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		usage()
	}
	configPath, err := filepath.Abs(pos[0])
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Ext(configPath), ".json") {
		return fmt.Errorf("erwartet eine JSON-Konfigurationsdatei: %s", pos[0])
	}
	cfg, err := vbxd.LoadConfig(configPath)
	if err != nil {
		return err
	}
	switch action {
	case "approve":
		message, err := vbxd.ApproveAPIKey(cfg)
		if err != nil {
			return err
		}
		fmt.Println(message)
		fmt.Println("Anschließend den Klartext-Schlüssel in die Übergabedatei legen und den Dienst starten.")
		return nil
	case "status":
		status, err := vbxd.APIKeyInitializationStatus(cfg)
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", cfg.Name, status)
		return nil
	default:
		return fmt.Errorf("unbekannte apikey-Aktion %q", action)
	}
}

// StartHint nennt den betriebssystemüblichen Befehl zum Starten des Dienstes.
// Die laufende Steuerung erfolgt bewusst nicht über vbxd.
func StartHint(name string) string {
	if runtime.GOOS == "windows" {
		return "sc.exe start " + name
	}
	return "systemctl start vbxd-" + name + ".service"
}
