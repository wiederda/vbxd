package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vbxd"
)

// failStartTestLogger zeichnet Meldungen des Fehlstartzählers auf, ohne eine
// echte Logdatei zu berühren.
type failStartTestLogger struct {
	mu        sync.Mutex
	infos     []string
	warnings  []string
	errors    []string
	criticals []string
}

func (l *failStartTestLogger) Infof(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(format, args...))
}

func (l *failStartTestLogger) Warnf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(format, args...))
}

func (l *failStartTestLogger) Errorf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errors = append(l.errors, fmt.Sprintf(format, args...))
}

func (l *failStartTestLogger) Criticalf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.criticals = append(l.criticals, fmt.Sprintf(format, args...))
}

func (l *failStartTestLogger) contains(entries []string, substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, entry := range entries {
		if strings.Contains(entry, substr) {
			return true
		}
	}
	return false
}

func (l *failStartTestLogger) hasWarning(substr string) bool  { return l.contains(l.warnings, substr) }
func (l *failStartTestLogger) hasError(substr string) bool    { return l.contains(l.errors, substr) }
func (l *failStartTestLogger) hasCritical(substr string) bool { return l.contains(l.criticals, substr) }

type failStartFakeStore struct {
	mu       sync.Mutex
	states   map[string]failStartState
	reads    int
	writes   int
	readErr  error
	writeErr error
}

func newFailStartFakeStore() *failStartFakeStore {
	return &failStartFakeStore{states: make(map[string]failStartState)}
}

func (s *failStartFakeStore) Read(name string) (failStartState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.readErr != nil {
		return failStartState{}, s.readErr
	}
	return s.states[name], nil
}

func (s *failStartFakeStore) Write(name string, state failStartState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.states == nil {
		s.states = make(map[string]failStartState)
	}
	s.states[name] = state
	return nil
}

func (s *failStartFakeStore) state(name string) failStartState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.states[name]
}

func (s *failStartFakeStore) writeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes
}

func newTestFailStartGuard(store failStartStore, log failStartLogger) *failStartGuard {
	return newFailStartGuard("svc", "/etc/vbxd/svc.json", store, log)
}

func TestFailStartGuardCountsFirstFourFailures(t *testing.T) {
	store := newFailStartFakeStore()
	log := &failStartTestLogger{}

	for i := 1; i <= 4; i++ {
		// Jeder Durchlauf erzeugt einen neuen Guard und liest den Zähler neu:
		// das entspricht einem neuen Prozess nach einem Dienstmanager-Neustart.
		guard := newTestFailStartGuard(store, log)
		cause := fmt.Errorf("Startfehler %d", i)
		called := false
		err := guard.Guard(func() error {
			called = true
			return cause
		})
		if !called {
			t.Fatalf("Versuch %d wurde nicht ausgeführt", i)
		}
		if !errors.Is(err, cause) {
			t.Fatalf("Versuch %d: Fehler = %v, erwartet %v", i, err, cause)
		}
		state := store.state("svc")
		if state.FailedStarts != i {
			t.Fatalf("Versuch %d: Zähler = %d, erwartet %d", i, state.FailedStarts, i)
		}
		if state.LastError != cause.Error() {
			t.Fatalf("Versuch %d: letzte Ursache = %q, erwartet %q", i, state.LastError, cause.Error())
		}
		if state.UpdatedAt == "" {
			t.Fatalf("Versuch %d: Zeitstempel fehlt", i)
		}
		if !log.hasWarning(fmt.Sprintf("%d von 5", i)) {
			t.Fatalf("Versuch %d: Warnung mit Zählerstand fehlt", i)
		}
	}
	if store.writeCount() != 4 {
		t.Fatalf("Schreibvorgänge = %d, erwartet 4 (keine Doppelzählung)", store.writeCount())
	}
}

func TestFailStartGuardFifthFailureStopsAutomaticRestart(t *testing.T) {
	store := newFailStartFakeStore()
	log := &failStartTestLogger{}
	cause := errors.New("dauerhafter Startfehler: OnStart schlägt fehl")

	attempts := 0
	for attempts < 10 {
		attempts++
		guard := newTestFailStartGuard(store, log)
		err := guard.Guard(func() error { return cause })
		if err == nil {
			// Exit-Code 0: Dienstmanager startet nicht automatisch neu.
			break
		}
	}
	if attempts != failStartThreshold {
		t.Fatalf("automatische Startversuche = %d, erwartet %d", attempts, failStartThreshold)
	}
	state := store.state("svc")
	if state.FailedStarts != failStartThreshold {
		t.Fatalf("Zähler nach Grenze = %d, erwartet %d", state.FailedStarts, failStartThreshold)
	}
	if state.LastError != cause.Error() {
		t.Fatalf("letzte Ursache = %q, erwartet %q", state.LastError, cause.Error())
	}
	if store.writeCount() != failStartThreshold {
		t.Fatalf("Schreibvorgänge = %d, erwartet %d", store.writeCount(), failStartThreshold)
	}
	if !log.hasCritical("nicht automatisch neu gestartet") {
		t.Fatal("kritischer Eintrag über die unterbundene automatische Neustartschleife fehlt")
	}
	if !log.hasCritical(cause.Error()) {
		t.Fatal("kritischer Eintrag nennt die letzte Fehlerursache nicht")
	}
}

func TestFailStartGuardSuccessResetsCounterAndKeepsLastError(t *testing.T) {
	store := newFailStartFakeStore()
	store.states["svc"] = failStartState{FailedStarts: 4, LastError: "vorheriger Startfehler"}
	log := &failStartTestLogger{}

	guard := newTestFailStartGuard(store, log)
	if err := guard.Guard(func() error { return nil }); err != nil {
		t.Fatalf("erfolgreicher Start lieferte Fehler: %v", err)
	}
	state := store.state("svc")
	if state.FailedStarts != 0 {
		t.Fatalf("Zähler nach Erfolg = %d, erwartet 0", state.FailedStarts)
	}
	if state.LastError != "vorheriger Startfehler" {
		t.Fatalf("letzte Fehlerursache nach Erfolg = %q, erwartet erhalten", state.LastError)
	}
	if store.writeCount() != 1 {
		t.Fatalf("Schreibvorgänge = %d, erwartet 1", store.writeCount())
	}
}

func TestFailStartGuardManualStartAfterLimit(t *testing.T) {
	store := newFailStartFakeStore()
	store.states["svc"] = failStartState{FailedStarts: failStartThreshold, LastError: "alter Fehler"}
	log := &failStartTestLogger{}

	guard := newTestFailStartGuard(store, log)
	called := false
	if err := guard.Guard(func() error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("manueller Start lieferte Fehler: %v", err)
	}
	if !called {
		t.Fatal("manueller Start nach Fehlerbehebung wurde nicht ausgeführt")
	}
	if state := store.state("svc"); state.FailedStarts != 0 {
		t.Fatalf("Zähler nach erfolgreichem manuellen Start = %d, erwartet 0", state.FailedStarts)
	}
	if !log.hasWarning("manueller Startversuch") {
		t.Fatal("Hinweis auf den manuellen Startversuch fehlt")
	}
}

func TestFailStartGuardFailedManualStartDoesNotRestartAutomatically(t *testing.T) {
	store := newFailStartFakeStore()
	store.states["svc"] = failStartState{FailedStarts: failStartThreshold, LastError: "alter Fehler"}
	log := &failStartTestLogger{}
	cause := errors.New("weiterhin defekte Konfiguration")

	guard := newTestFailStartGuard(store, log)
	called := false
	err := guard.Guard(func() error {
		called = true
		return cause
	})
	if !called {
		t.Fatal("manueller Startversuch wurde nicht ausgeführt")
	}
	if err != nil {
		t.Fatalf("nach fehlgeschlagenem manuellem Start Rückgabe = %v, erwartet nil (Exit-Code 0)", err)
	}
	state := store.state("svc")
	if state.FailedStarts != failStartThreshold {
		t.Fatalf("Zähler = %d, erwartet bei %d begrenzt", state.FailedStarts, failStartThreshold)
	}
	if state.LastError != cause.Error() {
		t.Fatalf("letzte Ursache = %q, erwartet %q", state.LastError, cause.Error())
	}
	if !log.hasCritical(cause.Error()) {
		t.Fatal("kritischer Eintrag nennt die Fehlerursache nicht")
	}
}

func TestFileFailStartStorePersistsAcrossProcessRestarts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	store := defaultFailStartStore()
	fileStore, ok := store.(fileFailStartStore)
	if !ok {
		t.Fatalf("Standard-Store = %T, erwartet fileFailStartStore", store)
	}
	expectedPath := filepath.Join(home, "state", "failstarts", "svc.json")
	if got := fileStore.path("svc"); got != expectedPath {
		t.Fatalf("Zählerpfad = %q, erwartet %q", got, expectedPath)
	}

	for i := 1; i <= 2; i++ {
		guard := newTestFailStartGuard(store, &failStartTestLogger{})
		if err := guard.Guard(func() error { return fmt.Errorf("Fehler %d", i) }); err == nil {
			t.Fatalf("Versuch %d: Fehler wurde nicht zurückgegeben", i)
		}
	}

	// Neuer Guard liest den Zähler aus der Datei, nicht aus dem Speicher.
	guard := newTestFailStartGuard(store, &failStartTestLogger{})
	called := false
	if err := guard.Guard(func() error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("erfolgreicher Start lieferte Fehler: %v", err)
	}
	if !called {
		t.Fatal("Start wurde nicht ausgeführt")
	}
	state, err := fileStore.Read("svc")
	if err != nil {
		t.Fatalf("Zähler lesen: %v", err)
	}
	if state.FailedStarts != 0 {
		t.Fatalf("Zähler nach Erfolg = %d, erwartet 0", state.FailedStarts)
	}
	if state.LastError != "Fehler 2" {
		t.Fatalf("letzte Ursache = %q, erwartet %q", state.LastError, "Fehler 2")
	}
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("Zählerdatei fehlt: %v", err)
	}
}

func TestFailStartGuardReadErrorStopsAutomaticRestart(t *testing.T) {
	store := newFailStartFakeStore()
	store.readErr = errors.New("Zählerdatei nicht lesbar")
	log := &failStartTestLogger{}
	cause := errors.New("Startfehler mit defektem Zähler")

	guard := newTestFailStartGuard(store, log)
	err := guard.Guard(func() error { return cause })
	if err != nil {
		t.Fatalf("Rückgabe = %v, erwartet nil (Exit-Code 0 bei defektem Zähler)", err)
	}
	if !log.hasWarning("nicht gelesen werden") {
		t.Fatal("Warnung über den Lesefehler fehlt")
	}
	if !log.hasError("nicht gelesen werden") {
		t.Fatal("Fehlereintrag über den Lesefehler fehlt")
	}
	if !log.hasCritical("nicht zuverlässig") {
		t.Fatal("kritischer Eintrag über den unzuverlässigen Zähler fehlt")
	}
	if !log.hasCritical(cause.Error()) {
		t.Fatal("Fehlerursache fehlt im kritischen Eintrag")
	}
	// Der Fehlstart wird trotzdem versucht zu speichern, damit die Datei
	// wieder einen gültigen Stand erhält; der Prozess beendet sich aber mit
	// Exit-Code 0, um eine Zählschleife ohne Persistenz zu vermeiden.
	state := store.state("svc")
	if state.FailedStarts != 1 || state.LastError != cause.Error() {
		t.Fatalf("gespeicherter Zustand = %+v, erwartet Zähler 1 mit Fehlerursache", state)
	}
}

func TestFailStartGuardWriteErrorStopsAutomaticRestart(t *testing.T) {
	store := newFailStartFakeStore()
	store.writeErr = errors.New("Zählerdatei schreibgeschützt")
	log := &failStartTestLogger{}
	cause := errors.New("Startfehler mit nicht schreibbarem Zähler")

	guard := newTestFailStartGuard(store, log)
	err := guard.Guard(func() error { return cause })
	if err != nil {
		t.Fatalf("Rückgabe = %v, erwartet nil (Exit-Code 0 bei Schreibfehler)", err)
	}
	if !log.hasError("nicht geschrieben werden") {
		t.Fatal("Fehlereintrag über den Schreibfehler fehlt")
	}
	if !log.hasCritical("nicht zuverlässig") {
		t.Fatal("kritischer Eintrag über den unzuverlässigen Zähler fehlt")
	}
	if !log.hasCritical(cause.Error()) {
		t.Fatal("Fehlerursache fehlt im kritischen Eintrag")
	}
	if store.writeCount() != 1 {
		t.Fatalf("Schreibversuche = %d, erwartet 1", store.writeCount())
	}
}

func TestFailStartGuardSuccessWriteErrorLogsWarning(t *testing.T) {
	store := newFailStartFakeStore()
	store.writeErr = errors.New("Zählerdatei nicht beschreibbar")
	store.states["svc"] = failStartState{FailedStarts: 2}
	log := &failStartTestLogger{}

	guard := newTestFailStartGuard(store, log)
	if err := guard.Guard(func() error { return nil }); err != nil {
		t.Fatalf("erfolgreicher Start lieferte Fehler: %v", err)
	}
	if !log.hasWarning("nicht zurückgesetzt werden") {
		t.Fatal("Warnung über das fehlgeschlagene Zurücksetzen fehlt")
	}
}

func TestFileFailStartStoreHandlesCorruptFileAsReadError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("VBXD_HOME", home)
	store := defaultFailStartStore()
	fileStore := store.(fileFailStartStore)
	if err := os.MkdirAll(fileStore.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileStore.path("svc"), []byte("{kein json"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := &failStartTestLogger{}
	guard := newTestFailStartGuard(store, log)
	cause := errors.New("Startfehler bei defekter Zählerdatei")
	if err := guard.Guard(func() error { return cause }); err != nil {
		t.Fatalf("Rückgabe = %v, erwartet nil (Exit-Code 0)", err)
	}
	if !log.hasWarning("ungültig") {
		t.Fatal("Warnung über die ungültige Zählerdatei fehlt")
	}
	state, err := fileStore.Read("svc")
	if err != nil {
		t.Fatalf("Zählerdatei wurde nicht repariert: %v", err)
	}
	if state.FailedStarts != 1 || state.LastError != cause.Error() {
		t.Fatalf("reparierter Zustand = %+v, erwartet Zähler 1 mit Fehlerursache", state)
	}
}

func TestFailStartGuardCountsFailureOnlyOncePerStart(t *testing.T) {
	store := newFailStartFakeStore()
	log := &failStartTestLogger{}
	guard := newTestFailStartGuard(store, log)
	shutdownErr := errors.New("Fehler beim Herunterfahren nach erfolgreichem Start")

	// onStarted setzt den Zähler zurück; ein späterer Fehler (z. B. beim
	// Herunterfahren) darf nicht zusätzlich als Fehlstart gezählt werden.
	err := guard.Guard(func() error {
		guard.success()
		guard.success()
		guard.failure(errors.New("darf nicht zählen"))
		return shutdownErr
	})
	if !errors.Is(err, shutdownErr) {
		t.Fatalf("Rückgabe = %v, erwartet %v", err, shutdownErr)
	}
	if store.writeCount() != 1 {
		t.Fatalf("Schreibvorgänge = %d, erwartet 1 (nur Erfolg)", store.writeCount())
	}
	if state := store.state("svc"); state.FailedStarts != 0 {
		t.Fatalf("Zähler = %d, erwartet 0", state.FailedStarts)
	}
}

func TestFailStateKeySeparatesServiceAndContainer(t *testing.T) {
	if got := failStateKey("DemoDienst", "/etc/vbxd.json"); got != "DemoDienst" {
		t.Fatalf("Dienstschlüssel = %q, erwartet DemoDienst", got)
	}
	if got := failStateKey("", "/etc/vbxd.json"); got != "vbxd" {
		t.Fatalf("Containerschlüssel = %q, erwartet vbxd", got)
	}
	if got := failStateName("../../etc/passwd"); got != "passwd" {
		t.Fatalf("Dateiname = %q, erwartet passwd", got)
	}
}

func TestSystemdUnitUsesVbxdFailStartCounterWithoutCompetingLimit(t *testing.T) {
	home := filepath.Join(t.TempDir(), "vbxd-home")
	t.Setenv("VBXD_HOME", home)
	cfg := &vbxd.Config{
		Name:        "DemoDienst",
		Description: "Beispiel für VBXD",
		Program:     "/opt/vbxd/demo/BeispielDienst.vbb",
		WorkingDir:  "/opt/vbxd/demo",
	}
	content := systemdUnitContent(cfg, "/etc/vbxd/demo.json", "/usr/local/bin/vbxd", []string{"VBX_FFMPEG=/usr/bin/ffmpeg"}, "auto", "vbxw")

	section := ""
	unitSection := map[string]string{}
	serviceSection := map[string]string{}
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch section {
		case "[Unit]":
			unitSection[key] = value
		case "[Service]":
			if key != "Environment" {
				serviceSection[key] = value
			}
		}
	}
	if unitSection["StartLimitIntervalSec"] != "0" {
		t.Fatalf("StartLimitIntervalSec = %q, erwartet 0 (VBXD führt den Zähler)", unitSection["StartLimitIntervalSec"])
	}
	if _, exists := unitSection["StartLimitBurst"]; exists {
		t.Fatal("StartLimitBurst darf nicht zusätzlich gesetzt sein")
	}
	if serviceSection["Restart"] != "on-failure" {
		t.Fatalf("Restart = %q, erwartet on-failure", serviceSection["Restart"])
	}
	if serviceSection["RestartSec"] != "5" {
		t.Fatalf("RestartSec = %q, erwartet 5", serviceSection["RestartSec"])
	}
	if serviceSection["Type"] != "simple" {
		t.Fatalf("Type = %q, erwartet simple", serviceSection["Type"])
	}
	wantExec := `"/usr/local/bin/vbxd" --service "DemoDienst" "/etc/vbxd/demo.json"`
	if serviceSection["ExecStart"] != wantExec {
		t.Fatalf("ExecStart = %q, erwartet %q", serviceSection["ExecStart"], wantExec)
	}
	if !strings.Contains(content, "Environment="+systemdEnvironmentValue("VBXD_HOME="+home)+"\n") {
		t.Fatalf("VBXD_HOME fehlt in der Unit: %q", content)
	}
	if !strings.Contains(content, "Environment="+systemdEnvironmentValue("VBX_FFMPEG=/usr/bin/ffmpeg")+"\n") {
		t.Fatalf("VBX_FFMPEG fehlt in der Unit: %q", content)
	}
	if serviceSection["User"] != "vbxw" {
		t.Fatalf("User = %q, erwartet vbxw", serviceSection["User"])
	}
	if !strings.Contains(content, "WantedBy=multi-user.target") {
		t.Fatalf("Install-Abschnitt fehlt: %q", content)
	}
}

func TestComposeRestartPolicyAndPersistentHome(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "compose.vbxd.yaml"))
	if err != nil {
		t.Fatalf("compose.vbxd.yaml lesen: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "restart: on-failure") {
		t.Fatalf("compose.vbxd.yaml verwendet nicht restart: on-failure:\n%s", content)
	}
	for _, forbidden := range []string{"restart: unless-stopped", "restart: always", "restart: on-failure:"} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("compose.vbxd.yaml enthält ungeeignete Neustartregel %q", forbidden)
		}
	}
	if !strings.Contains(content, `VBXD_HOME: "/var/lib/vbxd"`) {
		t.Fatal("VBXD_HOME zeigt nicht auf das persistente Datenverzeichnis")
	}
	if !strings.Contains(content, "- vbxd_data:/var/lib/vbxd") {
		t.Fatal("persistentes Daten-Volume vbxd_data fehlt")
	}
}
