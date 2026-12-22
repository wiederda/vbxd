package vbxd

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"vbxd/logging"
)

// lifecycleAPIServer ist ein testbarer APIServer, dessen Startfehler
// vorgegeben werden können. Er verändert weder Ports noch Dienstzustand.
type lifecycleAPIServer struct {
	mu          sync.Mutex
	startErrors []error
	startCalls  int
	started     bool
	stopCalls   int
}

func (s *lifecycleAPIServer) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := s.startCalls
	s.startCalls++
	if call < len(s.startErrors) && s.startErrors[call] != nil {
		return s.startErrors[call]
	}
	s.started = true
	return nil
}

func (s *lifecycleAPIServer) Stop(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopCalls++
	s.started = false
	return nil
}

func (s *lifecycleAPIServer) Started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

func (s *lifecycleAPIServer) Route(string, string, string, bool) error { return nil }

func (s *lifecycleAPIServer) counts() (starts, stops int, started bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startCalls, s.stopCalls, s.started
}

func useAPIFactoryForTest(t *testing.T, factory APIFactory) {
	t.Helper()
	SetAPIFactory(factory)
	t.Cleanup(restoreTestAPIFactory)
}

func newAPILifecycleRuntime(t *testing.T, src, bind string) (*Runtime, *logging.Logger) {
	t.Helper()
	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "api-lifecycle"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = true
	cfg.API.Bind = bind
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	return rt, log
}

func runtimeAPIFailureState(rt *Runtime) (bool, error) {
	rt.apiMu.Lock()
	defer rt.apiMu.Unlock()
	return rt.apiFailed.Load(), rt.apiStartErr
}

func runtimeAPIServerStarted(rt *Runtime) bool {
	rt.apiMu.Lock()
	server := rt.api
	rt.apiMu.Unlock()
	return server != nil && server.Started()
}

func TestRuntimeAPIStartRecordsNewAPIServerFailureAndClearsOnSuccess(t *testing.T) {
	cfg := testConfig()
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt := &Runtime{cfg: &cfg, log: log}

	SetAPIFactory(nil)
	t.Cleanup(restoreTestAPIFactory)
	if err := rt.APIStart(); !errors.Is(err, ErrAPIUnavailable) {
		t.Fatalf("APIStart ohne Factory = %v, erwartet %v", err, ErrAPIUnavailable)
	}
	failed, cause := runtimeAPIFailureState(rt)
	if !failed || !errors.Is(cause, ErrAPIUnavailable) {
		t.Fatalf("Fehlerzustand nach newAPIServer-Fehler = (%v, %v)", failed, cause)
	}

	// Ein späterer erfolgreicher Start muss den Fehlerzustand zurücksetzen.
	restoreTestAPIFactory()
	if err := rt.APIStart(); err != nil {
		t.Fatalf("APIStart nach Wiederherstellung der Factory: %v", err)
	}
	failed, cause = runtimeAPIFailureState(rt)
	if failed || cause != nil {
		t.Fatalf("Fehlerzustand nach erfolgreichem Start = (%v, %v)", failed, cause)
	}
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop: %v", err)
	}
}

func TestRuntimeAPIStartRejectsNilServerFromFactory(t *testing.T) {
	useAPIFactoryForTest(t, func(APIServerConfig, *logging.Logger) APIServer {
		return nil
	})
	cfg := testConfig()
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt := &Runtime{cfg: &cfg, log: log}

	err := rt.APIStart()
	if err == nil || !strings.Contains(err.Error(), "konnte nicht erzeugt werden") {
		t.Fatalf("APIStart mit nil-Server = %v", err)
	}
	if failed, cause := runtimeAPIFailureState(rt); !failed || cause == nil {
		t.Fatalf("Fehlerzustand nach nil-Server = (%v, %v)", failed, cause)
	}
}

func TestRuntimeStartFailsWhenAPIServerCannotBeCreated(t *testing.T) {
	SetAPIFactory(nil)
	t.Cleanup(restoreTestAPIFactory)
	rt, _ := newAPILifecycleRuntime(t, `
#use api

Sub OnStart()
    If IsError(api.Start()) Then
        Dim ignored = 0
    End If
End Sub

Sub OnStop()
    api.Stop()
End Sub
`, "127.0.0.1:0")

	err := rt.Start(context.Background())
	if !errors.Is(err, ErrAPIUnavailable) {
		t.Fatalf("Start = %v, erwartet %v", err, ErrAPIUnavailable)
	}
	if rt.Started() {
		t.Fatal("fehlgeschlagener Start meldet Started")
	}
}

func TestRuntimeStartPropagatesIgnoredAPIFailure(t *testing.T) {
	startErr := errors.New("TCP-Port belegt")
	server := &lifecycleAPIServer{startErrors: []error{startErr}}
	useAPIFactoryForTest(t, func(APIServerConfig, *logging.Logger) APIServer {
		return server
	})
	rt, _ := newAPILifecycleRuntime(t, `
#use api

Sub OnStart()
    If IsError(api.Start()) Then
        Dim ignored = 0
    End If
End Sub

Sub OnStop()
    api.Stop()
End Sub
`, "127.0.0.1:0")

	err := rt.Start(context.Background())
	if !errors.Is(err, startErr) {
		t.Fatalf("Start = %v, erwartet Ursache %v", err, startErr)
	}
	if !strings.Contains(err.Error(), "HTTP-API konnte nicht gestartet werden") {
		t.Fatalf("Startfehler nennt die API-Initialisierung nicht: %v", err)
	}
	if rt.Started() {
		t.Fatal("fehlgeschlagener Start meldet Started")
	}
	if starts, _, _ := server.counts(); starts != 1 {
		t.Fatalf("Startversuche = %d, erwartet 1", starts)
	}
}

func TestRuntimeStartSucceedsAfterSecondAPIAttemptInOnStart(t *testing.T) {
	firstErr := errors.New("erster API-Start fehlgeschlagen")
	server := &lifecycleAPIServer{startErrors: []error{firstErr, nil}}
	useAPIFactoryForTest(t, func(APIServerConfig, *logging.Logger) APIServer {
		return server
	})
	rt, _ := newAPILifecycleRuntime(t, `
#use api

Sub OnStart()
    If IsError(api.Start()) Then
        Dim ignored = 0
    End If
    api.Start()
End Sub

Sub OnStop()
    api.Stop()
End Sub
`, "127.0.0.1:0")

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start nach erfolgreichem zweiten API-Versuch: %v", err)
	}
	if !rt.Started() {
		t.Fatal("Start meldet nicht Started")
	}
	if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
		t.Fatalf("Fehlerzustand nach erfolgreichem zweiten Start = (%v, %v)", failed, cause)
	}
	starts, _, started := server.counts()
	if starts != 2 || !started {
		t.Fatalf("Serverzustand = (%d Starts, started=%v), erwartet (2, true)", starts, started)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if _, stops, started := server.counts(); stops != 1 || started {
		t.Fatalf("Serverzustand nach Shutdown = (%d Stops, started=%v), erwartet (1, false)", stops, started)
	}
}

func TestRuntimeAPIStartClearsPreviousFailureState(t *testing.T) {
	startErr := errors.New("erster API-Start fehlgeschlagen")
	server := &lifecycleAPIServer{startErrors: []error{startErr}}
	useAPIFactoryForTest(t, func(APIServerConfig, *logging.Logger) APIServer {
		return server
	})
	cfg := testConfig()
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt := &Runtime{cfg: &cfg, log: log}

	if err := rt.APIStart(); !errors.Is(err, startErr) {
		t.Fatalf("erster APIStart = %v, erwartet %v", err, startErr)
	}
	if failed, cause := runtimeAPIFailureState(rt); !failed || !errors.Is(cause, startErr) {
		t.Fatalf("Fehlerzustand nach Fehlstart = (%v, %v)", failed, cause)
	}
	if err := rt.APIStart(); err != nil {
		t.Fatalf("zweiter APIStart: %v", err)
	}
	if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
		t.Fatalf("Fehlerzustand nach erfolgreichem Start = (%v, %v)", failed, cause)
	}
	if !runtimeAPIServerStarted(rt) {
		t.Fatal("API meldet nach erfolgreichem Start nicht Started")
	}
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop: %v", err)
	}
}

func TestRuntimeAPIStopClearsFailureState(t *testing.T) {
	startErr := errors.New("API-Start fehlgeschlagen")
	server := &lifecycleAPIServer{startErrors: []error{startErr}}
	useAPIFactoryForTest(t, func(APIServerConfig, *logging.Logger) APIServer {
		return server
	})
	cfg := testConfig()
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt := &Runtime{cfg: &cfg, log: log}

	if err := rt.APIStart(); !errors.Is(err, startErr) {
		t.Fatalf("APIStart = %v, erwartet %v", err, startErr)
	}
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop: %v", err)
	}
	if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
		t.Fatalf("Fehlerzustand nach Stop = (%v, %v), erwartet (false, nil)", failed, cause)
	}
	// Der nächste Start muss ohne veralteten Fehlerzustand erfolgreich sein.
	if err := rt.APIStart(); err != nil {
		t.Fatalf("APIStart nach Stop: %v", err)
	}
	if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
		t.Fatalf("Fehlerzustand nach erneutem Start = (%v, %v)", failed, cause)
	}
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop nach erneutem Start: %v", err)
	}
}

func TestRuntimeAPIStartStopCycles(t *testing.T) {
	cfg := testConfig()
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	t.Cleanup(func() { _ = log.Close() })
	rt := &Runtime{cfg: &cfg, log: log}

	for cycle := 1; cycle <= 3; cycle++ {
		if err := rt.APIStart(); err != nil {
			t.Fatalf("Zyklus %d APIStart: %v", cycle, err)
		}
		if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
			t.Fatalf("Zyklus %d Fehlerzustand nach Start = (%v, %v)", cycle, failed, cause)
		}
		if !runtimeAPIServerStarted(rt) {
			t.Fatalf("Zyklus %d: API meldet nicht Started", cycle)
		}
		if err := rt.APIStop(); err != nil {
			t.Fatalf("Zyklus %d APIStop: %v", cycle, err)
		}
		if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
			t.Fatalf("Zyklus %d Fehlerzustand nach Stop = (%v, %v)", cycle, failed, cause)
		}
		if runtimeAPIServerStarted(rt) {
			t.Fatalf("Zyklus %d: API meldet nach Stop noch Started", cycle)
		}
	}
}

func TestRuntimeStartFailsOnOccupiedAPIPortAndRecovers(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := blocker.Addr().String()
	rt, _ := newAPILifecycleRuntime(t, `
#use api

Sub OnStart()
    If IsError(api.Start()) Then
        Dim ignored = 0
    End If
End Sub

Sub OnStop()
    api.Stop()
End Sub
`, addr)

	if err := rt.Start(context.Background()); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rt.Shutdown(ctx, ReasonStop)
		t.Fatal("Start mit belegtem API-Port wurde akzeptiert")
	}
	if rt.Started() {
		t.Fatal("fehlgeschlagener Start meldet Started")
	}
	if err := blocker.Close(); err != nil {
		t.Fatal(err)
	}

	// Nach Freigabe des Ports muss derselbe Dienst mit demselben Serverobjekt
	// erneut starten können.
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("zweiter Start nach Freigabe des Ports: %v", err)
	}
	if !rt.Started() {
		t.Fatal("zweiter Start meldet nicht Started")
	}
	if failed, cause := runtimeAPIFailureState(rt); failed || cause != nil {
		t.Fatalf("Fehlerzustand nach erfolgreichem Neustart = (%v, %v)", failed, cause)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}
