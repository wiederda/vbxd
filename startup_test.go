package vbxd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readLog liest die Logdatei eines Tests. Der Pfad entspricht dem
// Standard-Logverzeichnis unter VBXD_HOME.
func readLog(t *testing.T, home, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "logs", name+".log"))
	if err != nil {
		t.Fatalf("Logdatei %s: %v", name, err)
	}
	return string(data)
}

// TestStartupValidConfig prüft den erfolgreichen frühen Start: Der Logger wird
// vor der Signaturprüfung geöffnet, und eine gültige Konfiguration mit
// Schlüssel in VBX_SIGN_DIR wird angenommen.
func TestStartupValidConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	keyDir := t.TempDir()
	if err := writeSignIdentity(keyDir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VBX_SIGN_DIR", keyDir)

	dir := t.TempDir()
	path := filepath.Join(dir, "Start.json")
	content := `{"name":"Start","program":"program.vbb","log":{"file":"logs/Start.log"}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, log, err := Startup(path)
	if err != nil {
		t.Fatalf("gültige Konfiguration abgelehnt: %v", err)
	}
	if cfg == nil || log == nil {
		t.Fatal("Konfiguration oder Logger fehlt")
	}
	log.Close()
	if _, err := os.Stat(filepath.Join(dir, "logs", "Start.log")); err != nil {
		t.Fatalf("Logdatei wurde nicht angelegt: %v", err)
	}
}

// TestStartupMissingConfigLogsEarly prüft, dass bereits eine fehlende
// Konfigurationsdatei im Standard-Logverzeichnis protokolliert wird.
func TestStartupMissingConfigLogsEarly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	path := filepath.Join(t.TempDir(), "fehlt.json")

	cfg, log, err := Startup(path)
	if err == nil {
		t.Fatal("fehlende Konfiguration wurde akzeptiert")
	}
	if cfg != nil {
		t.Fatal("trotz Fehler wurde eine Konfiguration geliefert")
	}
	if log == nil {
		t.Fatal("kein Logger für den frühen Fehler")
	}
	log.Close()

	if !strings.Contains(err.Error(), path) {
		t.Fatalf("Fehler nennt den Pfad nicht: %v", err)
	}
	data := readLog(t, home, "fehlt")
	if !strings.Contains(data, "konnte nicht geladen werden") || !strings.Contains(data, path) {
		t.Fatalf("Logdatei enthält den Fehler nicht: %q", data)
	}
}

// TestStartupInvalidJSONLogsEarly prüft die Protokollierung bei beschädigter
// JSON-Datei.
func TestStartupInvalidJSONLogsEarly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{ungültig"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, log, err := Startup(path)
	if err == nil {
		t.Fatal("ungültiges JSON wurde akzeptiert")
	}
	if log == nil {
		t.Fatal("kein Logger für den frühen Fehler")
	}
	log.Close()

	data := readLog(t, home, "config")
	if !strings.Contains(data, "konnte nicht geladen werden") {
		t.Fatalf("Logdatei enthält den Fehler nicht: %q", data)
	}
}

// TestStartupSigningKeyMissingLogsSource prüft, dass ein fehlender
// öffentlicher Schlüssel mit Quelle, Verzeichnis und erwarteter Datei
// protokolliert wird. VBX_SIGN_DIR hat Vorrang; ein EXE-Fallback findet nicht
// statt.
func TestStartupSigningKeyMissingLogsSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	keyDir := t.TempDir()
	t.Setenv("VBX_SIGN_DIR", keyDir)

	dir := t.TempDir()
	path := filepath.Join(dir, "Signatur.json")
	content := `{"name":"Signatur","program":"program.vbb","log":{"file":"logs/Signatur.log"}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	_, log, err := Startup(path)
	if err == nil {
		t.Fatal("Start ohne öffentlichen Schlüssel wurde erlaubt")
	}
	if log == nil {
		t.Fatal("kein Logger für den Signaturfehler")
	}
	log.Close()

	for _, want := range []string{"VBX_SIGN_DIR", keyDir, "id_sig.pub", "Quelle"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Fehler enthält %q nicht: %v", want, err)
		}
	}
	logData, err := os.ReadFile(filepath.Join(dir, "logs", "Signatur.log"))
	if err != nil {
		t.Fatalf("Logdatei: %v", err)
	}
	for _, want := range []string{"VBX_SIGN_DIR", keyDir, "id_sig.pub"} {
		if !strings.Contains(string(logData), want) {
			t.Fatalf("Logdatei enthält %q nicht: %q", want, logData)
		}
	}
}

// TestStartupInvalidLogLevelFallsBack prüft, dass eine fehlerhafte
// Logging-Konfiguration selbst noch protokolliert wird.
func TestStartupInvalidLogLevelFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	dir := t.TempDir()
	path := filepath.Join(dir, "LogLevel.json")
	content := `{"name":"LogLevel","program":"program.vbb","log":{"level":"bogus"}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	_, log, err := Startup(path)
	if err == nil {
		t.Fatal("unbekannter Log-Level wurde akzeptiert")
	}
	if log == nil {
		t.Fatal("kein Ersatzlogger")
	}
	log.Close()

	if !strings.Contains(err.Error(), "Logging-Konfiguration") {
		t.Fatalf("Fehler nennt die Logging-Konfiguration nicht: %v", err)
	}
	data := readLog(t, home, "LogLevel")
	if !strings.Contains(data, "unbekannter Log-Level") || !strings.Contains(data, "Logging-Konfiguration") {
		t.Fatalf("Ersatzlog enthält den Fehler nicht: %q", data)
	}
}

// TestStartupUnwritableLogFileFallsBack prüft die Meldung, wenn die
// konfigurierte Logdatei nicht angelegt werden kann.
func TestStartupUnwritableLogFileFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("kein Verzeichnis"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(blocker, "vbxd.log")
	path := filepath.Join(dir, "BadLog.json")
	content := `{"name":"BadLog","program":"program.vbb","log":{"file":"` + filepath.ToSlash(logPath) + `"}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	_, log, err := Startup(path)
	if err == nil {
		t.Fatal("nicht anlegbare Logdatei wurde akzeptiert")
	}
	if log == nil {
		t.Fatal("kein Ersatzlogger")
	}
	log.Close()

	if !strings.Contains(err.Error(), "Logging-Konfiguration") || !strings.Contains(err.Error(), "blocker") {
		t.Fatalf("Fehler nennt Pfad/Ursache nicht: %v", err)
	}
	data := readLog(t, home, "BadLog")
	if !strings.Contains(data, "Logdatei") || !strings.Contains(data, "blocker") {
		t.Fatalf("Ersatzlog enthält den Fehler nicht: %q", data)
	}
}
