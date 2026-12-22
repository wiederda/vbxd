//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"vbxd"
	"vbxd/logging"
)

// recordingLogger erfasst Meldungen und Ereignisse der Dienststart-Tests,
// ohne eine echte Logdatei oder das Windows-Ereignisprotokoll zu berühren.
type recordingLogger struct {
	mu             sync.Mutex
	infos          []string
	warnings       []string
	errors         []string
	criticals      []string
	securityErrors []error
	startErrors    []error
	runtimeFatals  []error
}

func (l *recordingLogger) Infof(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) Warnf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) Errorf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errors = append(l.errors, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) Criticalf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.criticals = append(l.criticals, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) EventSecurityOperationFailed(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.securityErrors = append(l.securityErrors, err)
}

func (l *recordingLogger) EventServiceStartFailed(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.startErrors = append(l.startErrors, err)
}

func (l *recordingLogger) EventRuntimeFatalError(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runtimeFatals = append(l.runtimeFatals, err)
}

func (l *recordingLogger) containsCritical(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, msg := range l.criticals {
		if strings.Contains(msg, substr) {
			return true
		}
	}
	return false
}

func (l *recordingLogger) containsInfo(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, msg := range l.infos {
		if strings.Contains(msg, substr) {
			return true
		}
	}
	return false
}

func (l *recordingLogger) containsWarning(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, msg := range l.warnings {
		if strings.Contains(msg, substr) {
			return true
		}
	}
	return false
}

type recordingFailGuard struct {
	mu        sync.Mutex
	failures  int
	successes int
}

func (g *recordingFailGuard) markStartSuccess(string, failGuardLogger) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.successes++
}

func (g *recordingFailGuard) markStartFailure(string, failGuardLogger) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failures++
}

func (g *recordingFailGuard) counts() (failures, successes int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.failures, g.successes
}

type fakeFailGuardStore struct {
	mu       sync.Mutex
	values   map[string]int
	readErr  error
	writeErr error
}

func (s *fakeFailGuardStore) ReadFailedStarts(name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return 0, s.readErr
	}
	return s.values[name], nil
}

func (s *fakeFailGuardStore) WriteFailedStarts(name string, count int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.values == nil {
		s.values = make(map[string]int)
	}
	s.values[name] = count
	return nil
}

func (s *fakeFailGuardStore) value(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[name]
}

type setStartTypeCall struct {
	name      string
	startType uint32
}

type fakeFailGuardSCM struct {
	mu               sync.Mutex
	startTypes       map[string]uint32
	setCalls         []setStartTypeCall
	setErr           error
	actions          map[string][]uint32
	recoveryQueries  []string
	clearCalls       []string
	recoveryQueryErr error
	clearErr         error
}

func (s *fakeFailGuardSCM) StartType(name string) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	startType, ok := s.startTypes[name]
	if !ok {
		return 0, fmt.Errorf("Dienst %q nicht gefunden", name)
	}
	return startType, nil
}

func (s *fakeFailGuardSCM) SetStartType(name string, startType uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setCalls = append(s.setCalls, setStartTypeCall{name: name, startType: startType})
	if s.setErr != nil {
		return s.setErr
	}
	if s.startTypes == nil {
		s.startTypes = make(map[string]uint32)
	}
	s.startTypes[name] = startType
	return nil
}

func (s *fakeFailGuardSCM) RecoveryActions(name string) ([]uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recoveryQueries = append(s.recoveryQueries, name)
	if s.recoveryQueryErr != nil {
		return nil, s.recoveryQueryErr
	}
	return append([]uint32(nil), s.actions[name]...), nil
}

func (s *fakeFailGuardSCM) ClearRecoveryActions(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCalls = append(s.clearCalls, name)
	if s.clearErr != nil {
		return s.clearErr
	}
	delete(s.actions, name)
	return nil
}

func (s *fakeFailGuardSCM) setCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.setCalls)
}

func (s *fakeFailGuardSCM) clearCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clearCalls)
}

func newFailGuardFixture(initial int, startType uint32) (*failGuard, *fakeFailGuardStore, *fakeFailGuardSCM, *recordingLogger) {
	store := &fakeFailGuardStore{values: map[string]int{"svc": initial}}
	scm := &fakeFailGuardSCM{
		startTypes: map[string]uint32{"svc": startType},
		actions:    map[string][]uint32{},
	}
	return &failGuard{store: store, scm: scm}, store, scm, &recordingLogger{}
}

func TestFailGuardFourFailuresWithoutManualSwitch(t *testing.T) {
	guard, store, scm, log := newFailGuardFixture(0, windows.SERVICE_AUTO_START)
	for i := 1; i <= 4; i++ {
		guard.markStartFailure("svc", log)
		if got := store.value("svc"); got != i {
			t.Fatalf("nach Fehlstart %d: Zähler = %d, erwartet %d", i, got, i)
		}
	}
	if scm.setCallCount() != 0 {
		t.Fatalf("vor dem fünften Fehlstart wurde %d mal umgestellt", scm.setCallCount())
	}
	if !log.containsWarning("4 von 5") {
		t.Fatal("Warnung über den vierten Fehlstart fehlt")
	}
}

func TestFailGuardFifthFailureSwitchesToManualAndClearsRecovery(t *testing.T) {
	guard, store, scm, log := newFailGuardFixture(4, windows.SERVICE_AUTO_START)
	scm.actions["svc"] = []uint32{windows.SC_ACTION_RESTART}

	guard.markStartFailure("svc", log)

	if scm.setCallCount() != 1 {
		t.Fatalf("Umstellungen = %d, erwartet 1", scm.setCallCount())
	}
	call := scm.setCalls[0]
	if call.name != "svc" || call.startType != windows.SERVICE_DEMAND_START {
		t.Fatalf("Umstellung = %+v, erwartet svc auf SERVICE_DEMAND_START", call)
	}
	if scm.clearCallCount() != 1 {
		t.Fatalf("Recovery-Bereinigungen = %d, erwartet 1", scm.clearCallCount())
	}
	if got := store.value("svc"); got != 0 {
		t.Fatalf("Zähler nach Umstellung = %d, erwartet 0", got)
	}
	if !log.containsCritical("auf Manuell gesetzt") {
		t.Fatal("kritischer Eintrag über die Umstellung fehlt")
	}
	if !log.containsInfo("SCM-Recovery-Aktionen") {
		t.Fatal("Eintrag über entfernte Recovery-Aktionen fehlt")
	}
}

func TestFailGuardChangeServiceConfigErrorLogsCritical(t *testing.T) {
	guard, store, scm, log := newFailGuardFixture(4, windows.SERVICE_AUTO_START)
	scm.setErr = windows.ERROR_ACCESS_DENIED

	guard.markStartFailure("svc", log)

	if scm.setCallCount() != 1 {
		t.Fatalf("Umstellungen = %d, erwartet 1", scm.setCallCount())
	}
	if got := store.value("svc"); got != 5 {
		t.Fatalf("Zähler nach fehlgeschlagener Umstellung = %d, erwartet 5", got)
	}
	if scm.clearCallCount() != 0 {
		t.Fatalf("Recovery-Bereinigungen = %d, erwartet 0", scm.clearCallCount())
	}
	if !log.containsCritical("SERVICE_CHANGE_CONFIG") {
		t.Fatal("kritischer Eintrag nennt das fehlende Recht nicht")
	}
	if !log.containsCritical(windows.ERROR_ACCESS_DENIED.Error()) {
		t.Fatal("kritischer Eintrag nennt die Ursache nicht")
	}
	if len(log.securityErrors) != 1 || !errors.Is(log.securityErrors[0], windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("Security-Ereignisse = %v, erwartet ERROR_ACCESS_DENIED", log.securityErrors)
	}
}

func TestFailGuardRecoveryClearErrorLogsCritical(t *testing.T) {
	guard, _, scm, log := newFailGuardFixture(4, windows.SERVICE_AUTO_START)
	scm.actions["svc"] = []uint32{windows.SC_ACTION_RESTART}
	clearErr := errors.New("Recovery-Bereinigung verweigert")
	scm.clearErr = clearErr

	guard.markStartFailure("svc", log)

	if scm.clearCallCount() != 1 {
		t.Fatalf("Recovery-Bereinigungen = %d, erwartet 1", scm.clearCallCount())
	}
	if !log.containsCritical(clearErr.Error()) {
		t.Fatal("kritischer Eintrag nennt den Fehler der Recovery-Bereinigung nicht")
	}
	if len(log.securityErrors) != 1 || !errors.Is(log.securityErrors[0], clearErr) {
		t.Fatalf("Security-Ereignisse = %v, erwartet %v", log.securityErrors, clearErr)
	}
}

func TestFailGuardSuccessResetsCounter(t *testing.T) {
	guard, store, _, log := newFailGuardFixture(4, windows.SERVICE_AUTO_START)
	guard.markStartSuccess("svc", log)
	if got := store.value("svc"); got != 0 {
		t.Fatalf("Zähler nach Erfolg = %d, erwartet 0", got)
	}
}

func TestFailGuardNonAutomaticStartResetsCounter(t *testing.T) {
	guard, store, scm, log := newFailGuardFixture(3, windows.SERVICE_DEMAND_START)
	guard.markStartFailure("svc", log)
	if got := store.value("svc"); got != 0 {
		t.Fatalf("Zähler bei manuellem Dienst = %d, erwartet 0", got)
	}
	if scm.setCallCount() != 0 {
		t.Fatalf("manueller Dienst wurde %d mal umgestellt", scm.setCallCount())
	}
	if !log.containsInfo("nicht auf Automatisch gesetzt") {
		t.Fatal("Hinweis auf nicht-automatischen Starttyp fehlt")
	}
}

type fakeRuntime struct {
	startErr       error
	startPanic     any
	shutdownErr    error
	shutdownPanic  any
	shutdownCalled bool
}

func (r *fakeRuntime) Start(context.Context) error {
	if r.startPanic != nil {
		panic(r.startPanic)
	}
	return r.startErr
}

func (r *fakeRuntime) Shutdown(context.Context, string) error {
	r.shutdownCalled = true
	if r.shutdownPanic != nil {
		panic(r.shutdownPanic)
	}
	return r.shutdownErr
}

func (r *fakeRuntime) Pause() error    { return nil }
func (r *fakeRuntime) Continue() error { return nil }

func executeTestHandler(t *testing.T, rt serviceRuntime, guard failGuardOps) (bool, uint32, []svc.Status, *recordingLogger) {
	t.Helper()
	log := &recordingLogger{}
	h := &handler{
		rt:       rt,
		cfg:      &vbxd.Config{Name: "svc", ShutdownTimeout: 100},
		log:      log,
		recorder: newStartRecorder(guard, "svc"),
	}
	changes := make(chan svc.Status, 8)
	requests := make(chan svc.ChangeRequest)
	close(requests)
	svcSpecific, code := h.Execute(nil, requests, changes)
	close(changes)
	var statuses []svc.Status
	for status := range changes {
		statuses = append(statuses, status)
	}
	return svcSpecific, code, statuses, log
}

func TestHandlerCountsRuntimeStartFailure(t *testing.T) {
	startErr := errors.New("Dienststart fehlgeschlagen: OnStart: api.Start: Port belegt")
	guard := &recordingFailGuard{}
	svcSpecific, code, _, log := executeTestHandler(t, &fakeRuntime{startErr: startErr}, guard)

	if svcSpecific || code != 1 {
		t.Fatalf("Rückgabe = (%v, %d), erwartet (false, 1)", svcSpecific, code)
	}
	failures, successes := guard.counts()
	if failures != 1 || successes != 0 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (1, 0)", failures, successes)
	}
	if !log.containsCritical(startErr.Error()) {
		t.Fatal("kritischer Eintrag mit der Startursache fehlt")
	}
	if len(log.startErrors) != 1 || !errors.Is(log.startErrors[0], startErr) {
		t.Fatalf("Startfehlerereignisse = %v, erwartet %v", log.startErrors, startErr)
	}
}

func TestHandlerCountsPanicDuringRuntimeStart(t *testing.T) {
	guard := &recordingFailGuard{}
	svcSpecific, code, _, log := executeTestHandler(t, &fakeRuntime{startPanic: "Startfehler"}, guard)

	if svcSpecific || code != 1 {
		t.Fatalf("Rückgabe = (%v, %d), erwartet (false, 1)", svcSpecific, code)
	}
	failures, successes := guard.counts()
	if failures != 1 || successes != 0 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (1, 0)", failures, successes)
	}
	if !log.containsCritical("Panic: Startfehler") {
		t.Fatal("Panic wurde nicht protokolliert")
	}
	if len(log.runtimeFatals) != 1 || !strings.Contains(log.runtimeFatals[0].Error(), "Panic: Startfehler") {
		t.Fatalf("RuntimeFatalError-Ereignisse = %v, erwartet Panic-Ursache", log.runtimeFatals)
	}
}

func TestHandlerSuccessResetsCounter(t *testing.T) {
	guard := &recordingFailGuard{}
	rt := &fakeRuntime{}
	svcSpecific, code, statuses, _ := executeTestHandler(t, rt, guard)

	if svcSpecific || code != 0 {
		t.Fatalf("Rückgabe = (%v, %d), erwartet (false, 0)", svcSpecific, code)
	}
	failures, successes := guard.counts()
	if failures != 0 || successes != 1 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (0, 1)", failures, successes)
	}
	if len(statuses) == 0 || statuses[len(statuses)-1].State != svc.Running {
		t.Fatalf("Statusfolge enthält nicht Running: %+v", statuses)
	}
	if !rt.shutdownCalled {
		t.Fatal("Shutdown wurde nach Kanalende nicht aufgerufen")
	}
}

func TestHandlerPanicAfterSuccessfulStartDoesNotCountAsStartFailure(t *testing.T) {
	guard := &recordingFailGuard{}
	rt := &fakeRuntime{shutdownPanic: "später Panic"}
	// Der Kanal wird geschlossen, nachdem Start erfolgreich war; der Panic
	// tritt erst in Shutdown auf. Der Zähler wurde bereits zurückgesetzt.
	svcSpecific, code, _, log := executeTestHandler(t, rt, guard)

	if svcSpecific || code != 1 {
		t.Fatalf("Rückgabe = (%v, %d), erwartet (false, 1)", svcSpecific, code)
	}
	failures, successes := guard.counts()
	if failures != 0 || successes != 1 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (0, 1)", failures, successes)
	}
	if len(log.runtimeFatals) != 1 {
		t.Fatalf("RuntimeFatalError-Ereignisse = %v, erwartet 1", log.runtimeFatals)
	}
}

func newRunTestLogger(t *testing.T) (*logging.Logger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vbxd.log")
	log, err := logging.New(logging.Options{Level: "debug", File: path, Service: "svc"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log, path
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testRunDeps(log *logging.Logger) windowsServiceDeps {
	return windowsServiceDeps{
		isWindowsService:  func() (bool, error) { return true, nil },
		resolveConfigPath: func(_, path string) (string, error) { return path, nil },
		startup: func(string) (*vbxd.Config, *logging.Logger, error) {
			return &vbxd.Config{Name: "svc"}, log, nil
		},
		prepareAPIKey: func(*vbxd.Config, *logging.Logger) (bool, error) { return false, nil },
		newRuntime: func(*vbxd.Config, *logging.Logger) (serviceRuntime, error) {
			return &fakeRuntime{}, nil
		},
		runService: func(string, svc.Handler) error { return nil },
		guard:      &recordingFailGuard{},
		fallbackLogger: func(string, string) *logging.Logger {
			return log
		},
	}
}

func TestRunCountsStartupConfigurationFailure(t *testing.T) {
	t.Setenv("VBXD_HOME", t.TempDir())
	guard := &recordingFailGuard{}
	deps := testRunDeps(nil)
	deps.guard = guard
	deps.resolveConfigPath = func(_, path string) (string, error) { return path, nil }
	deps.startup = vbxd.Startup
	deps.runService = func(string, svc.Handler) error {
		t.Fatal("Dienststart darf bei Startkonfigurationsfehler nicht aufgerufen werden")
		return nil
	}
	deps.prepareAPIKey = func(*vbxd.Config, *logging.Logger) (bool, error) {
		t.Fatal("PrepareAPIKey darf bei Startkonfigurationsfehler nicht aufgerufen werden")
		return false, nil
	}
	deps.newRuntime = func(*vbxd.Config, *logging.Logger) (serviceRuntime, error) {
		t.Fatal("NewRuntime darf bei Startkonfigurationsfehler nicht aufgerufen werden")
		return nil, nil
	}

	err := runWindowsService("svc", filepath.Join(t.TempDir(), "kaputt.json"), deps)
	if err == nil {
		t.Fatal("Startfehler der Konfiguration wurde nicht zurückgegeben")
	}
	failures, successes := guard.counts()
	if failures != 1 || successes != 0 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (1, 0)", failures, successes)
	}
}

func TestRunCountsPrepareAPIKeyFailure(t *testing.T) {
	log, path := newRunTestLogger(t)
	guard := &recordingFailGuard{}
	deps := testRunDeps(log)
	deps.guard = guard
	keyErr := errors.New("API-Schlüssel konnte nicht vorbereitet werden")
	deps.prepareAPIKey = func(*vbxd.Config, *logging.Logger) (bool, error) { return false, keyErr }

	err := runWindowsService("svc", "cfg.json", deps)
	if !errors.Is(err, keyErr) {
		t.Fatalf("Fehler = %v, erwartet %v", err, keyErr)
	}
	failures, _ := guard.counts()
	if failures != 1 {
		t.Fatalf("Fehlstarts = %d, erwartet 1", failures)
	}
	if !strings.Contains(readFileString(t, path), keyErr.Error()) {
		t.Fatal("Ursache des API-Schlüssel-Fehlers fehlt im Log")
	}
}

func TestRunCountsNewRuntimeFailure(t *testing.T) {
	log, path := newRunTestLogger(t)
	guard := &recordingFailGuard{}
	deps := testRunDeps(log)
	deps.guard = guard
	runtimeErr := errors.New("Programm fehlt")
	deps.newRuntime = func(*vbxd.Config, *logging.Logger) (serviceRuntime, error) {
		return nil, runtimeErr
	}

	err := runWindowsService("svc", "cfg.json", deps)
	if !errors.Is(err, runtimeErr) {
		t.Fatalf("Fehler = %v, erwartet %v", err, runtimeErr)
	}
	failures, _ := guard.counts()
	if failures != 1 {
		t.Fatalf("Fehlstarts = %d, erwartet 1", failures)
	}
	if !strings.Contains(readFileString(t, path), runtimeErr.Error()) {
		t.Fatal("Ursache des Runtime-Fehlers fehlt im Log")
	}
}

func TestRunCountsRunServiceFailure(t *testing.T) {
	log, path := newRunTestLogger(t)
	guard := &recordingFailGuard{}
	deps := testRunDeps(log)
	deps.guard = guard
	runErr := errors.New("StartServiceCtrlDispatcher fehlgeschlagen")
	deps.runService = func(string, svc.Handler) error { return runErr }

	err := runWindowsService("svc", "cfg.json", deps)
	if !errors.Is(err, runErr) {
		t.Fatalf("Fehler = %v, erwartet %v", err, runErr)
	}
	failures, _ := guard.counts()
	if failures != 1 {
		t.Fatalf("Fehlstarts = %d, erwartet 1", failures)
	}
	if !strings.Contains(readFileString(t, path), runErr.Error()) {
		t.Fatal("Ursache des Dienststartfehlers fehlt im Log")
	}
}

func TestRunCountsPanicDuringStartup(t *testing.T) {
	log, path := newRunTestLogger(t)
	guard := &recordingFailGuard{}
	deps := testRunDeps(log)
	deps.guard = guard
	deps.startup = func(string) (*vbxd.Config, *logging.Logger, error) {
		panic("Startup-Panic")
	}

	err := runWindowsService("svc", "cfg.json", deps)
	if err == nil || !strings.Contains(err.Error(), "Panic: Startup-Panic") {
		t.Fatalf("Fehler = %v, erwartet Panic-Fehler", err)
	}
	failures, successes := guard.counts()
	if failures != 1 || successes != 0 {
		t.Fatalf("Fehlstartschutz = (%d Fehlstarts, %d Erfolge), erwartet (1, 0)", failures, successes)
	}
	if !strings.Contains(readFileString(t, path), "Panic: Startup-Panic") {
		t.Fatal("Panic wurde nicht protokolliert")
	}
}

func TestRunPreservesOriginalErrorWhenGuardSwitchFails(t *testing.T) {
	log, path := newRunTestLogger(t)
	store := &fakeFailGuardStore{values: map[string]int{"svc": 4}}
	switchErr := errors.New("ChangeServiceConfig: SERVICE_CHANGE_CONFIG verweigert")
	scm := &fakeFailGuardSCM{
		startTypes: map[string]uint32{"svc": windows.SERVICE_AUTO_START},
		actions:    map[string][]uint32{},
		setErr:     switchErr,
	}
	deps := testRunDeps(log)
	deps.guard = &failGuard{store: store, scm: scm}
	originalErr := errors.New("ursprüngliche Startursache: Programmstart fehlgeschlagen")
	deps.newRuntime = func(*vbxd.Config, *logging.Logger) (serviceRuntime, error) {
		return nil, originalErr
	}

	err := runWindowsService("svc", "cfg.json", deps)
	if !errors.Is(err, originalErr) {
		t.Fatalf("Rückgabefehler = %v, ursprüngliche Ursache %v wurde nicht erhalten", err, originalErr)
	}
	if scm.setCallCount() != 1 {
		t.Fatalf("Umstellungen = %d, erwartet 1", scm.setCallCount())
	}
	if got := store.value("svc"); got != 5 {
		t.Fatalf("Zähler = %d, erwartet 5", got)
	}
	content := readFileString(t, path)
	if !strings.Contains(content, originalErr.Error()) {
		t.Fatal("ursprüngliche Startursache fehlt im Log")
	}
	if !strings.Contains(content, switchErr.Error()) {
		t.Fatal("Fehler der Umstellung fehlt im Log")
	}
	if !strings.Contains(content, "SERVICE_CHANGE_CONFIG") {
		t.Fatal("Hinweis auf das erforderliche Recht fehlt im Log")
	}
}
