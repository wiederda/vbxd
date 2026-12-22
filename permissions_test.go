package vbxd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vbxd/logging"
)

func runtimeWithSystemServices(allowed map[string][]string) *Runtime {
	cfg := testConfig()
	cfg.SystemServices = &SystemServicesConfig{Allowed: allowed}
	return &Runtime{cfg: &cfg}
}

// TestServiceControlAllowed prüft die Freigabeliste: Jede Aktion muss für den
// konkreten Dienst ausdrücklich genannt sein. restart ist nicht durch start und
// stop abgedeckt.
func TestServiceControlAllowed(t *testing.T) {
	rt := runtimeWithSystemServices(map[string][]string{
		"Spooler": {"Start", "stop"},
		"W32Time": {"STOP", "restart"},
	})

	// Dienstnamen und Aktionen werden ohne Beachtung der Groß-/Kleinschreibung
	// und ohne umgebende Leerzeichen verglichen.
	if err := rt.ServiceControlAllowed("start", "spooler"); err != nil {
		t.Fatalf("start Spooler: %v", err)
	}
	if err := rt.ServiceControlAllowed("STOP", " W32TIME "); err != nil {
		t.Fatalf("stop W32Time: %v", err)
	}
	if err := rt.ServiceControlAllowed("restart", "W32Time"); err != nil {
		t.Fatalf("restart W32Time: %v", err)
	}

	// Nicht aufgeführte Aktionen, Dienste und Aktionen sind verboten.
	if err := rt.ServiceControlAllowed("restart", "Spooler"); err == nil {
		t.Fatal("nicht freigegebener Neustart wurde erlaubt")
	}
	if err := rt.ServiceControlAllowed("start", "W32Time"); err == nil {
		t.Fatal("nicht freigegebene Aktion wurde erlaubt")
	}
	if err := rt.ServiceControlAllowed("start", "AndererDienst"); err == nil {
		t.Fatal("nicht freigegebener Dienst wurde gestartet")
	}
	if err := rt.ServiceControlAllowed("delete", "Spooler"); err == nil {
		t.Fatal("unbekannte Aktion wurde erlaubt")
	}
	if err := rt.ServiceControlAllowed("start", "  "); err == nil {
		t.Fatal("leerer Dienstname wurde erlaubt")
	}
}

// TestServiceControlMissingConfig belegt, dass eine fehlende Freigabeliste
// niemals als uneingeschränkte Erlaubnis gilt.
func TestServiceControlMissingConfig(t *testing.T) {
	cfg := testConfig()
	rt := &Runtime{cfg: &cfg}
	if err := rt.ServiceControlAllowed("start", "Spooler"); err == nil {
		t.Fatal("Dienststeuerung ohne system_services wurde erlaubt")
	}
}

// TestServiceControlEmptyAllowed belegt, dass eine leere Freigabeliste alles
// sperrt.
func TestServiceControlEmptyAllowed(t *testing.T) {
	rt := runtimeWithSystemServices(map[string][]string{})
	if err := rt.ServiceControlAllowed("start", "Spooler"); err == nil {
		t.Fatal("Dienststeuerung mit leerer Liste wurde erlaubt")
	}
}

// TestServiceControlDeniedIsLogged stellt sicher, dass eine verweigerte
// Aktion mit Dienst und Aktion im Protokoll erscheint.
func TestServiceControlDeniedIsLogged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vbxd.log")
	log, err := logging.New(logging.Options{Level: "debug", File: path})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	rt := runtimeWithSystemServices(map[string][]string{"Spooler": {"start"}})
	rt.log = log
	if err := rt.ServiceControlAllowed("restart", "Spooler"); err == nil {
		t.Fatal("nicht freigegebener Neustart wurde erlaubt")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "verweigert") || !strings.Contains(text, "restart") || !strings.Contains(text, "Spooler") {
		t.Fatalf("Verweigerung wurde nicht protokolliert:\n%s", text)
	}
}

// TestServiceControlErrorIsLogged prüft die Protokollierung eines
// Ausführungsfehlers nach erteilter Freigabe.
func TestServiceControlErrorIsLogged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vbxd.log")
	log, err := logging.New(logging.Options{Level: "debug", File: path})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	rt := runtimeWithSystemServices(nil)
	rt.log = log
	rt.LogServiceControlError("stop", "Spooler", errors.New("Zugriff verweigert"))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "fehlgeschlagen") || !strings.Contains(text, "Zugriff verweigert") {
		t.Fatalf("Ausführungsfehler wurde nicht protokolliert:\n%s", text)
	}
}

// TestServiceControlFromProgramIsDenied prüft den vollständigen Weg vom
// VBB-Programm über das Builtin bis zur zentralen Prüfung in VBXD: Ein nicht
// freigegebener Dienst erreicht den Dienstmanager nicht, das Programm erhält
// einen Fehlerwert und die Verweigerung steht im Protokoll.
func TestServiceControlFromProgramIsDenied(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "result.txt"))
	src := fmt.Sprintf(`
Sub OnStart()
    file.AppendLine("%s", service.Start("AndererDienst"))
End Sub

Sub OnStop()
End Sub
`, out)

	program := buildProgram(t, "#use service\n"+src)
	cfg := testConfig()
	cfg.Name = "service-denied"
	cfg.Program = program
	cfg.SystemServices = &SystemServicesConfig{Allowed: map[string][]string{
		"Spooler": {"start"},
	}}

	logPath := filepath.Join(t.TempDir(), "vbxd.log")
	log, err := logging.New(logging.Options{Level: "debug", File: logPath})
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "nicht freigegeben") {
		t.Fatalf("Programm erhielt keinen Fehlerwert: %q", data)
	}

	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logData), "AndererDienst") || !strings.Contains(string(logData), "verweigert") {
		t.Fatalf("Verweigerung wurde nicht protokolliert:\n%s", logData)
	}
}
