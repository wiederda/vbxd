package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnvironmentVariables sind die Umgebungsvariablen, die VBXD auswertet. Sie
// wirken auf WASM-Plugins, den FFmpeg-Aufruf und das Signaturverzeichnis. Bei
// der Dienstinstallation werden sie aus der aufrufenden Umgebung übernommen
// und dauerhaft im Dienst hinterlegt, weil ein Dienst die Umgebung seiner
// Installationsshell nicht erbt.
var EnvironmentVariables = []string{
	"VBX_FFMPEG",
	"VBX_PLUGIN_PATH",
	"VBX_PLUGIN_CACHE",
	"VBX_SIGN_DIR",
}

// ServiceEnvironment liest die unterstützten Umgebungsvariablen aus der
// aktuellen Umgebung und liefert sie als KEY=VALUE-Zuweisungen. Relative
// Verzeichnisangaben werden absolut gespeichert, weil der Dienst ein anderes
// Arbeitsverzeichnis besitzt als die Installation.
func ServiceEnvironment() ([]string, error) {
	var out []string
	for _, key := range EnvironmentVariables {
		value := strings.TrimSpace(os.Getenv(key))
		if value == "" {
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("%s darf keine Zeilenumbrüche enthalten", key)
		}
		out = append(out, key+"="+normalizeEnvironmentValue(key, value))
	}
	return out, nil
}

// normalizeEnvironmentValue macht Pfadangaben absolut. Reine Befehlsnamen wie
// "ffmpeg" bleiben unverändert und werden vom Dienst über PATH gesucht.
func normalizeEnvironmentValue(key, value string) string {
	switch key {
	case "VBX_PLUGIN_PATH", "VBX_PLUGIN_CACHE", "VBX_SIGN_DIR":
		if abs, err := filepath.Abs(value); err == nil {
			return filepath.Clean(abs)
		}
	case "VBX_FFMPEG":
		if filepath.IsAbs(value) {
			return filepath.Clean(value)
		}
		// Ein relativer Pfad ist nur dann ein Pfad, wenn er ein
		// Verzeichnistrennzeichen enthält; sonst ist es ein PATH-Befehl.
		if strings.ContainsAny(value, `/\`) {
			if abs, err := filepath.Abs(value); err == nil {
				return filepath.Clean(abs)
			}
		}
	}
	return value
}

// systemdEnvironmentValue setzt einen Wert für Environment= in einer
// systemd-Unit in Anführungszeichen und maskiert die dort ausgewerteten
// Zeichen (Backslash, Anführungszeichen, Prozent-Spezifizierer).
func systemdEnvironmentValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, `%`, `%%`)
	return `"` + value + `"`
}
