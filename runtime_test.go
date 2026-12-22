package vbxd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"vbx-core/bytecode"
	"vbx-core/compiler"
	"vbx-core/jit"
	"vbx-core/parser"
	"vbxd/logging"
)

// buildProgram übersetzt VBX-Quelltext in eine signierte Maschinencode-.vbb
// und liefert deren Pfad. Der Testlauf benötigt amd64 (der Codegenerator
// erzeugt amd64).
func buildProgram(t *testing.T, src string) string {
	return buildProgramMode(t, src, bytecode.ModeService)
}

// buildProgramMode übersetzt VBX-Quelltext mit einem festen Laufzeitmodus und
// signiert die Datei mit dem Testherausgeber.
func buildProgramMode(t *testing.T, src, mode string) string {
	path := buildProgramUnsigned(t, src, mode)
	signProgram(t, path)
	return path
}

// buildProgramUnsigned schreibt die Maschinencode-Datei ohne Signatur. Damit
// lassen sich die Ablehnungsfälle prüfen.
func buildProgramUnsigned(t *testing.T, src, mode string) string {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Skip("Maschinencode-Tests benötigen amd64")
	}
	dir := t.TempDir()
	var modules []string
	stmts, err := parser.ParseSource(src, parser.Options{
		File:           "test.vb",
		BaseDir:        dir,
		StrictIncludes: true,
		ExtractUse: func(lines []string) ([]string, []string) {
			var mods []string
			for i, l := range lines {
				trim := strings.TrimSpace(l)
				if !strings.HasPrefix(strings.ToLower(trim), "#use") {
					continue
				}
				for _, m := range strings.Split(trim[len("#use"):], ",") {
					m = strings.Trim(strings.TrimSpace(m), `"'`)
					if m != "" {
						mods = append(mods, m)
					}
				}
				lines[i] = ""
			}
			return lines, mods
		},
		OnModules: func(m []string) { modules = append(modules, m...) },
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	chunk, err := compiler.Compile("test.vb", stmts)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	chunk.Modules = modules
	chunk.Mode = mode

	path := filepath.Join(dir, "test.vbb")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := jit.WriteMachineFile(f, runtime.GOOS, "amd64", chunk); err != nil || !ok {
		f.Close()
		t.Fatalf("Maschinencode schreiben: ok=%v err=%v", ok, err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func testLogger(t *testing.T) *logging.Logger {
	t.Helper()
	log, err := logging.New(logging.Options{
		Level: "debug",
		File:  filepath.Join(t.TempDir(), "vbxd.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return log
}

func TestRuntimeLifecycleAndTimer(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "events.txt"))
	src := fmt.Sprintf(`
Dim ticks = 0
Dim starts = 0
Dim stops = 0

Sub OnStart()
    starts = starts + 1
    file.AppendLine("%s", "start")
    timer.Start("tick", 20)
End Sub

Sub OnTimer_tick()
    ticks = ticks + 1
    file.AppendLine("%s", "tick")
End Sub

Sub OnStop()
    stops = stops + 1
    file.AppendLine("%s", "stop")
End Sub
`, out, out, out)

	program := buildProgram(t, "#use timer\n"+src)
	cfg := testConfig()
	cfg.Name = "test"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000

	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 3 {
		t.Fatalf("zu wenige Ereignisse: %q", lines)
	}
	if lines[0] != "start" {
		t.Fatalf("OnStart nicht zuerst: %q", lines)
	}
	if lines[len(lines)-1] != "stop" {
		t.Fatalf("OnStop nicht zuletzt: %q", lines)
	}
	ticks := 0
	for _, l := range lines {
		if l == "tick" {
			ticks++
		}
	}
	if ticks < 2 {
		t.Fatalf("zu wenige Timer-Auslösungen: %d (%q)", ticks, lines)
	}
	if rt.Started() {
		t.Fatal("Runtime meldet nach Shutdown noch Started")
	}
}

// TestShutdownRetainsTimersForOnStop stellt sicher, dass OnStop die bereits
// vom Herunterfahren gestoppten Timer weiterhin ansprechen kann. Andernfalls
// erzeugt ein timer.Stop in OnStop einen Fehler im Datei-Log.
func TestShutdownRetainsTimersForOnStop(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "events.txt"))
	src := fmt.Sprintf(`
Sub OnStart()
    timer.Start("tick", 20)
End Sub

Sub OnStop()
    timer.Stop("tick")
    timer.StopAll()
    file.AppendLine("%s", "stop-ok")
End Sub
`, out)

	program := buildProgram(t, "#use timer\n"+src)
	cfg := testConfig()
	cfg.Name = "shutdown-timers"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000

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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "stop-ok" {
		t.Fatalf("OnStop unerwartet: %q", data)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "existiert nicht") {
		t.Fatalf("OnStop konnte Timer nicht stoppen:\n%s", logData)
	}
}

// newTimerRuntime erstellt eine Runtime ohne geladenes Programm. Die Timer-
// Verwaltung lässt sich damit direkt prüfen; Rückrufe laufen mangels VM ins
// Leere und werden nur protokolliert.
func newTimerRuntime(t *testing.T) *Runtime {
	t.Helper()
	program := filepath.Join(t.TempDir(), "timer.vbb")
	if err := os.WriteFile(program, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Name = "timer-test"
	cfg.Program = program
	log := testLogger(t)
	t.Cleanup(func() { log.Close() })

	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.ctx, rt.cancel = ctx, cancel
	t.Cleanup(func() {
		cancel()
		rt.stopAllTimers()
		rt.wg.Wait()
	})
	return rt
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Bedingung nicht innerhalb des Timeouts erfüllt")
}

func TestTimerLifecycleAPI(t *testing.T) {
	rt := newTimerRuntime(t)

	if err := rt.TimerStart("a", time.Hour, false); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !rt.TimerExists("a") {
		t.Fatal("Timer 'a' fehlt nach Start")
	}
	if ok, err := rt.TimerEnabled("a"); err != nil || !ok {
		t.Fatalf("Enabled nach Start: %v, %v", ok, err)
	}
	if d, err := rt.TimerInterval("a"); err != nil || d != time.Hour {
		t.Fatalf("Interval nach Start: %s, %v", d, err)
	}

	// Ein erneuter Start ersetzt keinen zweiten Timer, sondern aktualisiert
	// Intervall und Aktivierung.
	if err := rt.TimerStart("a", 2*time.Hour, false); err != nil {
		t.Fatalf("Start (aktualisieren): %v", err)
	}
	if d, err := rt.TimerInterval("a"); err != nil || d != 2*time.Hour {
		t.Fatalf("Interval nach erneutem Start: %s, %v", d, err)
	}

	// Stop behält Definition und Intervall.
	if err := rt.TimerStop("a"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !rt.TimerExists("a") {
		t.Fatal("Timer 'a' wurde durch Stop entfernt")
	}
	if ok, err := rt.TimerEnabled("a"); err != nil || ok {
		t.Fatalf("Enabled nach Stop: %v, %v", ok, err)
	}
	if d, err := rt.TimerInterval("a"); err != nil || d != 2*time.Hour {
		t.Fatalf("Interval nach Stop: %s, %v", d, err)
	}

	// SetInterval auf einem gestoppten Timer ändert nur den gespeicherten Wert.
	if err := rt.TimerSetInterval("a", 3*time.Hour); err != nil {
		t.Fatalf("SetInterval: %v", err)
	}
	if ok, _ := rt.TimerEnabled("a"); ok {
		t.Fatal("SetInterval hat einen gestoppten Timer aktiviert")
	}
	if d, err := rt.TimerInterval("a"); err != nil || d != 3*time.Hour {
		t.Fatalf("Interval nach SetInterval: %s, %v", d, err)
	}

	// Restart verwendet das zuletzt gespeicherte Intervall.
	if err := rt.TimerRestart("a"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if ok, err := rt.TimerEnabled("a"); err != nil || !ok {
		t.Fatalf("Enabled nach Restart: %v, %v", ok, err)
	}
	if d, err := rt.TimerInterval("a"); err != nil || d != 3*time.Hour {
		t.Fatalf("Interval nach Restart: %s, %v", d, err)
	}

	if err := rt.TimerStart("b", time.Hour, false); err != nil {
		t.Fatalf("Start 'b': %v", err)
	}
	if err := rt.TimerStopAll(); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
	for _, name := range []string{"a", "b"} {
		if !rt.TimerExists(name) {
			t.Fatalf("Timer '%s' wurde durch StopAll entfernt", name)
		}
		if ok, _ := rt.TimerEnabled(name); ok {
			t.Fatalf("Timer '%s' ist nach StopAll noch aktiv", name)
		}
	}

	if err := rt.TimerStop("fehlt"); err == nil {
		t.Fatal("Stop mit unbekanntem Namen lieferte keinen Fehler")
	}
	if err := rt.TimerRestart("fehlt"); err == nil {
		t.Fatal("Restart mit unbekanntem Namen lieferte keinen Fehler")
	}
	if err := rt.TimerSetInterval("fehlt", time.Second); err == nil {
		t.Fatal("SetInterval mit unbekanntem Namen lieferte keinen Fehler")
	}
	if _, err := rt.TimerEnabled("fehlt"); err == nil {
		t.Fatal("Enabled mit unbekanntem Namen lieferte keinen Fehler")
	}
	if _, err := rt.TimerInterval("fehlt"); err == nil {
		t.Fatal("Interval mit unbekanntem Namen lieferte keinen Fehler")
	}

	if err := rt.TimerStart("x", 0, false); err == nil {
		t.Fatal("Start mit Intervall 0 lieferte keinen Fehler")
	}
	if err := rt.TimerStart("x", -time.Second, false); err == nil {
		t.Fatal("Start mit negativem Intervall lieferte keinen Fehler")
	}
	if err := rt.TimerSetInterval("a", 0); err == nil {
		t.Fatal("SetInterval mit Intervall 0 lieferte keinen Fehler")
	}
}

// TestTimerNamesAreCaseInsensitive prüft, dass Timer-Namen innerhalb eines
// Dienstes ohne Beachtung der Groß-/Kleinschreibung verglichen werden.
func TestTimerNamesAreCaseInsensitive(t *testing.T) {
	rt := newTimerRuntime(t)

	if err := rt.TimerStart("Tick", time.Hour, false); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !rt.TimerExists("tick") {
		t.Fatal("Timer wurde unter anderer Schreibweise nicht gefunden")
	}
	if err := rt.TimerSetInterval("TICK", 2*time.Hour); err != nil {
		t.Fatalf("SetInterval: %v", err)
	}
	if d, err := rt.TimerInterval("tick"); err != nil || d != 2*time.Hour {
		t.Fatalf("Interval: %s, %v", d, err)
	}
	if err := rt.TimerStop("tIcK"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if ok, err := rt.TimerEnabled("Tick"); err != nil || ok {
		t.Fatalf("Enabled nach Stop: %v, %v", ok, err)
	}
}

// TestTimerAPIEndToEnd prüft die Timer-Funktionen aus VBX heraus: Status,
// Intervalländerung, Stop, Restart und StopAll.
func TestTimerAPIEndToEnd(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "timer-api.txt"))
	src := fmt.Sprintf(`
#use timer, file

Dim r = ""

Sub OnStart()
    timer.Start("a", 1000)
    If timer.Enabled("a") Then
        r = r & "start-enabled;"
    End If
    If timer.Interval("a") = 1000 Then
        r = r & "i1;"
    End If

    timer.SetInterval("a", 2000)
    If timer.Interval("a") = 2000 Then
        r = r & "i2;"
    End If

    timer.Stop("a")
    If timer.Enabled("a") = False Then
        r = r & "stop-disabled;"
    End If
    If timer.Interval("a") = 2000 Then
        r = r & "stop-interval;"
    End If

    timer.Restart("a")
    If timer.Enabled("a") Then
        r = r & "restart-enabled;"
    End If

    timer.StopAll()
    If timer.Enabled("a") = False Then
        r = r & "stopall-disabled;"
    End If

    timer.Start("b", 500)
    timer.Start("b", 1500)
    If timer.Interval("b") = 1500 Then
        r = r & "update;"
    End If

    file.WriteAllText("%s", r)
End Sub

Sub OnStop()
End Sub
`, out)

	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "timer-api-e2e"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000

	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	want := "start-enabled;i1;i2;stop-disabled;stop-interval;restart-enabled;stopall-disabled;update;"
	if string(data) != want {
		t.Fatalf("Timer-API-Ausgabe:\n got: %q\nwant: %q", data, want)
	}
}

func TestTimerOneShotStopsAndCanRestart(t *testing.T) {
	rt := newTimerRuntime(t)

	if err := rt.TimerStart("once", 20*time.Millisecond, true); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, time.Second, func() bool {
		ok, err := rt.TimerEnabled("once")
		return err == nil && !ok
	})
	if !rt.TimerExists("once") {
		t.Fatal("einmaliger Timer wurde nach der Auslösung entfernt")
	}
	if d, err := rt.TimerInterval("once"); err != nil || d != 20*time.Millisecond {
		t.Fatalf("Interval nach einmaliger Auslösung: %s, %v", d, err)
	}

	if err := rt.TimerRestart("once"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if ok, err := rt.TimerEnabled("once"); err != nil || !ok {
		t.Fatalf("Enabled nach Restart: %v, %v", ok, err)
	}
	waitFor(t, time.Second, func() bool {
		ok, err := rt.TimerEnabled("once")
		return err == nil && !ok
	})
}

func TestRuntimeAPIAndAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	src := `
#use api

Sub OnStart()
    Dim n = 1 + 1
    api.Route("GET", "/api/status", "Status")
    api.Route("POST", "/api/echo", "Echo")
    api.Route("GET", "/api/item/{id}", "Item")
    api.Route("GET", "/api/privat", "Privat", True)
    api.Route("PATCH", "/api/patch", "Patch")
    api.Route("HEAD", "/api/head", "Head")
    api.Start()
End Sub

Function Status(req)
    Status = api.Response(200, "ok")
End Function

Function Echo(req)
    Echo = api.Response(200, req["body"], "text/plain")
End Function

Function Item(req)
    Dim id = req["params"]["id"]
    Item = api.Response(200, "item=" & id)
End Function

Function Privat(req)
    Privat = api.Response(200, "privat")
End Function

Function Patch(req)
    Patch = api.Response(200, "patch")
End Function

Function Head(req)
    Head = api.Response(200, "head")
End Function

Sub OnStop()
    api.Stop()
End Sub
`
	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "api-test"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = true
	cfg.API.Bind = addr
	cfg.API.APIKey = "geheim"
	cfg.API.AllowedMethods = []string{"GET", "HEAD", "OPTIONS", "POST", "PATCH"}
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx, ReasonStop); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	base := "http://" + addr
	client := &http.Client{Timeout: 3 * time.Second}

	do := func(method, path, body, token string) (int, string) {
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("X-API-Key", token)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var sb strings.Builder
		buf := make([]byte, 1024)
		for {
			n, err := r.Body.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return r.StatusCode, sb.String()
	}

	// GET ist ohne Token erlaubt.
	if code, body := do("GET", "/api/status", "", ""); code != 200 || body != "ok" {
		t.Fatalf("anonymes GET status: %d %q", code, body)
	}
	// Ein ungültiger Token wird auch bei GET abgelehnt.
	if code, _ := do("GET", "/api/status", "", "falsch"); code != http.StatusUnauthorized {
		t.Fatalf("GET mit ungültigem Token: %d", code)
	}
	// Schreibende Methoden benötigen einen Token.
	if code, _ := do("POST", "/api/echo", "hallo", ""); code != http.StatusUnauthorized {
		t.Fatalf("POST ohne Token: %d", code)
	}
	if code, body := do("POST", "/api/echo", "hallo", "geheim"); code != 200 || body != "hallo" {
		t.Fatalf("POST echo: %d %q", code, body)
	}
	if code, body := do("PATCH", "/api/patch", "", "geheim"); code != 200 || body != "patch" {
		t.Fatalf("PATCH: %d %q", code, body)
	}
	// Ausdrücklich geschützte GET-Route.
	if code, _ := do("GET", "/api/privat", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("geschütztes GET ohne Token: %d", code)
	}
	if code, body := do("GET", "/api/privat", "", "geheim"); code != 200 || body != "privat" {
		t.Fatalf("geschütztes GET mit Token: %d %q", code, body)
	}
	if code, body := do("GET", "/api/item/42", "", ""); code != 200 || body != "item=42" {
		t.Fatalf("GET item: %d %q", code, body)
	}
	if code, _ := do("HEAD", "/api/head", "", ""); code != 200 {
		t.Fatalf("HEAD: %d", code)
	}
	if code, _ := do("OPTIONS", "/api/status", "", ""); code != http.StatusNoContent {
		t.Fatalf("OPTIONS: %d", code)
	}
	// Der automatische API Explorer unterliegt derselben Authentifizierung und
	// zeigt interne sowie VBB-Routen aus dem zentralen Register.
	if code, _ := do("GET", "/", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("API Explorer ohne Token: %d", code)
	}
	code, explorer := do("GET", "/", "", "geheim")
	if code != http.StatusOK || !strings.Contains(explorer, "VBXD API Explorer") {
		t.Fatalf("API Explorer: %d", code)
	}
	for _, want := range []string{"/api/status", "Status", "/api/item/{id}", "Item", "/health", "VBXD", "VBB", "method-get", "method-post"} {
		if !strings.Contains(explorer, want) {
			t.Errorf("API Explorer enthält %q nicht", want)
		}
	}
	if code, _ := do("DELETE", "/api/status", "", "geheim"); code != http.StatusMethodNotAllowed {
		t.Fatalf("nicht erlaubte Methode: %d", code)
	}
}

func TestRuntimeAPIRejectsReservedExplorerRoute(t *testing.T) {
	program := buildProgram(t, `
#use api

Sub OnStart()
    api.Route("GET", "/", "Root")
    api.Start()
End Sub

Function Root(req)
    Root = api.Response(200, "root")
End Function

Sub OnStop()
    api.Stop()
End Sub
`)
	cfg := testConfig()
	cfg.Name = "root-reserved"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = true
	cfg.API.Bind = "127.0.0.1:0"
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	err = rt.Start(context.Background())
	if err == nil {
		t.Fatal("Start mit VBB-Route auf / wurde akzeptiert")
	}
	if !strings.Contains(err.Error(), `Route "/" is reserved by the VBXD API Explorer`) {
		t.Fatalf("Startfehler nennt den Konflikt nicht: %v", err)
	}
}

func TestRuntimeInternalHealthcheckDefaultAndOverride(t *testing.T) {
	startService := func(t *testing.T, src, name string) (string, func()) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close()

		program := buildProgram(t, src)
		cfg := testConfig()
		cfg.Name = name
		cfg.Program = program
		cfg.ShutdownTimeout = 3000
		cfg.API.Enabled = true
		cfg.API.Bind = addr
		cfg.API.APIKey = "geheim"
		cfg.API.AllowedMethods = []string{"GET", "HEAD", "OPTIONS"}
		log := testLogger(t)
		rt, err := NewRuntime(&cfg, log)
		if err != nil {
			log.Close()
			t.Fatal(err)
		}
		if err := rt.Start(context.Background()); err != nil {
			log.Close()
			t.Fatalf("Start: %v", err)
		}
		return "http://" + addr, func() {
			defer log.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := rt.Shutdown(ctx, ReasonStop); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
		}
	}

	client := &http.Client{Timeout: 3 * time.Second}
	do := func(method, url, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("X-API-Key", token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}

	// Ohne eigene /health-Registrierung bleibt der interne Standard aktiv.
	base, stop := startService(t, `
#use api

Sub OnStart()
    api.Route("GET", "/api/status", "Status")
    api.Start()
End Sub

Function Status(req)
    Status = api.Response(200, "ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`, "health-standard")
	if code, _ := do("GET", base+"/health", ""); code != http.StatusUnauthorized {
		stop()
		t.Fatalf("GET /health ohne Token: %d", code)
	}
	code, body := do("GET", base+"/health", "geheim")
	if code != http.StatusOK {
		stop()
		t.Fatalf("GET /health: %d %s", code, body)
	}
	var health map[string]any
	if err := json.Unmarshal([]byte(body), &health); err != nil {
		stop()
		t.Fatalf("Health-Antwort kein JSON: %v (%q)", err, body)
	}
	if health["status"] != "ok" || health["service"] != "health-standard" {
		stop()
		t.Fatalf("Health-Antwort = %v", health)
	}
	started, ok := health["started"].(string)
	if !ok {
		stop()
		t.Fatalf("started fehlt: %v", health)
	}
	if _, err := time.Parse(time.RFC3339, started); err != nil {
		stop()
		t.Fatalf("started nicht RFC3339: %q", started)
	}
	if uptime, ok := health["uptime"].(string); !ok || uptime == "" {
		stop()
		t.Fatalf("uptime fehlt: %v", health)
	}
	stop()

	// Eine eigene Route auf /health ersetzt die interne Implementierung.
	base, stop = startService(t, `
#use api

Sub OnStart()
    api.Route("GET", "/health", "GetHealth")
    api.Start()
End Sub

Function GetHealth(req)
    GetHealth = api.Response(200, "eigener-health")
End Function

Sub OnStop()
    api.Stop()
End Sub
`, "health-override")
	code, body = do("GET", base+"/health", "geheim")
	if code != http.StatusOK || body != "eigener-health" {
		stop()
		t.Fatalf("überschriebener Healthcheck: %d %q", code, body)
	}
	code, explorerHTML := do("GET", base+"/", "geheim")
	if code != http.StatusOK {
		stop()
		t.Fatalf("API Explorer nach Health-Überschreibung: %d", code)
	}
	if !strings.Contains(explorerHTML, "GetHealth") || strings.Contains(explorerHTML, "Standard-Healthcheck") {
		stop()
		t.Fatalf("Health-Überschreibung im API Explorer nicht korrekt")
	}
	if got := strings.Count(explorerHTML, `"path":"/health"`); got != 1 {
		stop()
		t.Fatalf("Healthroute erscheint %d-mal im API Explorer", got)
	}
	stop()
}

func TestRuntimeAPIDisabledNoServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	program := buildProgram(t, `
Sub OnStart()
    Dim n = 0
End Sub

Sub OnStop()
End Sub
`)
	cfg := testConfig()
	cfg.Name = "api-off"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = false
	cfg.API.Bind = addr
	log := testLogger(t)
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		log.Close()
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		log.Close()
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		defer log.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx, ReasonStop); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	// Bei deaktivierter API darf kein Port geöffnet sein.
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Fatalf("deaktivierte API öffnet Port %s", addr)
	}
	// Auch die direkte Registrierung wird abgelehnt.
	if err := rt.APIRoute("GET", "/x", "Status", false); err == nil {
		t.Fatal("APIRoute bei deaktivierter API wurde akzeptiert")
	}
	if err := rt.APIStart(); err == nil {
		t.Fatal("APIStart bei deaktivierter API wurde akzeptiert")
	}
}

func TestRuntimeOnAccessReceivesClientIP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	out := filepath.ToSlash(filepath.Join(t.TempDir(), "ip.txt"))
	src := fmt.Sprintf(`
#use api, file

Function OnAccess(ip)
    file.WriteAllText("%s", ip)
    OnAccess = True
End Function

Sub OnStart()
    api.Route("GET", "/x", "Status")
    api.Start()
End Sub

Function Status(req)
    Status = api.Response(200, "ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`, out)

	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "access-allow"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = true
	cfg.API.Bind = addr
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx, ReasonStop); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "127.0.0.1" {
		t.Fatalf("OnAccess erhielt %q", data)
	}
}

func TestRuntimeOnAccessDeniesRequest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "handler.txt"))
	src := fmt.Sprintf(`
#use api, file

Function OnAccess(ip)
    OnAccess = False
End Function

Sub OnStart()
    api.Route("GET", "/x", "Status")
    api.Start()
End Sub

Function Status(req)
    file.WriteAllText("%s", "hit")
    Status = api.Response(200, "ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`, marker)

	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "access-deny"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.API.Enabled = true
	cfg.API.Bind = addr
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx, ReasonStop); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.FromSlash(marker)); !os.IsNotExist(err) {
		t.Fatalf("Handler wurde trotz OnAccess=False ausgeführt: %v", err)
	}
}

func TestShutdownTimeout(t *testing.T) {
	src := `
#use timer

Sub OnStart()
    Dim n = 0
End Sub

Sub OnStop()
    timer.Delay(5000)
End Sub
`
	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "timeout-test"
	cfg.Program = program
	cfg.ShutdownTimeout = 200
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	start := time.Now()
	err = rt.Shutdown(context.Background(), ReasonStop)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("erwartet Timeout-Fehler")
	}
	if !strings.Contains(err.Error(), "Timeout") {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Shutdown dauerte %s trotz 200ms-Timeout", elapsed)
	}
}

func TestOnStartErrorFailsStart(t *testing.T) {
	src := `
Sub OnStart()
    Dim x = 1 / 0
End Sub

Sub OnStop()
    Dim y = 0
End Sub
`
	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "start-fail"
	cfg.Program = program
	cfg.ShutdownTimeout = 1000

	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err == nil {
		t.Fatal("Start hätte fehlschlagen müssen")
	}
	if rt.Started() {
		t.Fatal("fehlgeschlagener Start meldet Started")
	}
}

func TestRuntimeRejectsInteractiveVBB(t *testing.T) {
	program := buildProgramMode(t, `
Sub OnStart()
    Dim n = 0
End Sub

Sub OnStop()
    Dim n = 0
End Sub
`, bytecode.ModeInteractive)
	cfg := testConfig()
	cfg.Name = "interactive-test"
	cfg.Program = program

	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	err = rt.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "nicht für den Dienstbetrieb") {
		t.Fatalf("Start hätte den interaktiven Modus ablehnen müssen: %v", err)
	}
}

func TestRuntimeRequiresLifecycleProcedures(t *testing.T) {
	cases := map[string]string{
		"ohne OnStart": `
Sub OnStop()
    Dim n = 0
End Sub
`,
		"ohne OnStop": `
Sub OnStart()
    Dim n = 0
End Sub
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			program := buildProgram(t, src)
			cfg := testConfig()
			cfg.Name = "lifecycle-test"
			cfg.Program = program

			log := testLogger(t)
			defer log.Close()
			rt, err := NewRuntime(&cfg, log)
			if err != nil {
				t.Fatal(err)
			}
			err = rt.Start(context.Background())
			if err == nil || !strings.Contains(err.Error(), "verpflichtende Prozedur") {
				t.Fatalf("Start hätte fehlende Lebenszyklusprozedur ablehnen müssen: %v", err)
			}
		})
	}
}
