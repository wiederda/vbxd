package vbxd

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"vbxd/timercalendar"
)

// calendarFreeAddr liefert eine freie Loopback-Adresse für einen kurzen
// Testlauf.
func calendarFreeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// calendarGet führt eine GET-Anfrage aus. token wird optional als X-API-Key
// gesendet.
func calendarGet(t *testing.T, url, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-API-Key", token)
	}
	client := &http.Client{Timeout: 3 * time.Second}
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

func calendarDialFails(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Fatalf("HTTP-Listener ist unter %s erreichbar", addr)
	}
}

// startCalendarRuntime startet einen Dienst aus Quelltext und meldet ihn für
// das kontrollierte Beenden an. Die Konfiguration bleibt für den Aufrufer
// lesbar.
func startCalendarRuntime(t *testing.T, cfg *Config, src string) *Runtime {
	t.Helper()
	cfg.Program = buildProgram(t, src)
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 3000
	}
	log := testLogger(t)
	rt, err := NewRuntime(cfg, log)
	if err != nil {
		log.Close()
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		log.Close()
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rt.Shutdown(ctx, ReasonStop); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		log.Close()
	})
	return rt
}

func TestRuntimeTimerCalendarWithoutAPIAndAPIStart(t *testing.T) {
	addr := calendarFreeAddr(t)
	cfg := testConfig()
	cfg.Name = "timer-kalender"
	cfg.HTTP.Bind = addr
	cfg.Calendar.Enabled = true
	cfg.API.Enabled = false
	rt := startCalendarRuntime(t, &cfg, `
#use timer

Sub OnStart()
    timer.StartDaily("alpha", "06:30")
    timer.StartWeekly("alpha-weekly", "Montag", "07:00")
End Sub

Sub OnStop()
End Sub
`)
	base := "http://" + addr

	code, body := calendarGet(t, base+"/timer", "")
	if code != http.StatusOK {
		t.Fatalf("GET /timer: %d %s", code, body)
	}
	for _, want := range []string{"Timer-Kalender", "alpha", "alpha-weekly", "Mo", "So"} {
		if !strings.Contains(body, want) {
			t.Errorf("Kalender enthält %q nicht", want)
		}
	}
	for _, path := range []string{"/health", "/", "/api/status"} {
		if code, _ := calendarGet(t, base+path, ""); code != http.StatusNotFound {
			t.Errorf("%s ohne aktivierte API: %d, erwartet 404", path, code)
		}
	}

	// Ein API-Start ist bei deaktivierter API unzulässig und darf den
	// Kalender-Betrieb nicht beeinträchtigen.
	if err := rt.APIStart(); err == nil {
		t.Fatal("APIStart bei deaktivierter API wurde akzeptiert")
	}
	if code, _ := calendarGet(t, base+"/timer", ""); code != http.StatusOK {
		t.Fatalf("GET /timer nach abgelehntem APIStart: %d", code)
	}
}

func TestRuntimeTimerCalendarAndAPISharedListener(t *testing.T) {
	addr := calendarFreeAddr(t)
	cfg := testConfig()
	cfg.Name = "timer-shared"
	cfg.HTTP.Bind = addr
	cfg.Calendar.Enabled = true
	cfg.API.Enabled = true
	cfg.API.APIKey = "geheim"
	cfg.API.AllowedMethods = []string{"GET", "HEAD"}
	rt := startCalendarRuntime(t, &cfg, `
#use api, timer

Sub OnStart()
    timer.StartDaily("alpha", "06:30")
    api.Route("GET", "/api/status", "Status", True)
End Sub

Function Status(req)
    Status = api.Response(200, "api-ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`)
	base := "http://" + addr

	// Der Kalender ist sofort über den gemeinsamen Listener erreichbar,
	// obwohl die VBB api.Start() nicht aufgerufen hat.
	code, body := calendarGet(t, base+"/timer", "")
	if code != http.StatusOK || !strings.Contains(body, "alpha") {
		t.Fatalf("GET /timer vor APIStart: %d %s", code, body)
	}
	code, _ = calendarGet(t, base+"/timer", "falsch")
	if code != http.StatusOK {
		t.Fatalf("GET /timer mit ungültigem API-Token: %d", code)
	}
	for _, path := range []string{"/api/status", "/health", "/"} {
		if code, _ := calendarGet(t, base+path, "geheim"); code != http.StatusNotFound {
			t.Errorf("%s vor APIStart: %d, erwartet 404", path, code)
		}
	}

	// APIStart aktiviert die API-Routen auf demselben Listener; ein zweiter
	// Bind-Versuch auf denselben Port wäre fehlgeschlagen.
	if err := rt.APIStart(); err != nil {
		t.Fatalf("APIStart auf gemeinsamem Listener: %v", err)
	}
	if code, _ := calendarGet(t, base+"/api/status", ""); code != http.StatusUnauthorized {
		t.Fatalf("API ohne Token nach APIStart: %d", code)
	}
	code, body = calendarGet(t, base+"/api/status", "geheim")
	if code != http.StatusOK || body != "api-ok" {
		t.Fatalf("GET /api/status: %d %q", code, body)
	}
	if code, _ := calendarGet(t, base+"/health", "geheim"); code != http.StatusOK {
		t.Fatalf("GET /health: %d", code)
	}
	code, explorer := calendarGet(t, base+"/", "geheim")
	if code != http.StatusOK || !strings.Contains(explorer, "/timer") || !strings.Contains(explorer, "Timer-Kalender") {
		t.Fatalf("API Explorer listet Timer-Kalender nicht: %d", code)
	}
	if code, _ := calendarGet(t, base+"/timer", ""); code != http.StatusOK {
		t.Fatalf("GET /timer nach APIStart: %d", code)
	}

	// APIStop nimmt nur die API-Routen zurück; der Listener bleibt für den
	// Kalender bestehen.
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop: %v", err)
	}
	if code, _ := calendarGet(t, base+"/api/status", "geheim"); code != http.StatusNotFound {
		t.Fatalf("API nach APIStop: %d, erwartet 404", code)
	}
	if code, _ := calendarGet(t, base+"/timer", ""); code != http.StatusOK {
		t.Fatalf("Kalender nach APIStop: %d", code)
	}
	if err := rt.APIStart(); err != nil {
		t.Fatalf("erneuter APIStart: %v", err)
	}
	if code, body := calendarGet(t, base+"/api/status", "geheim"); code != http.StatusOK || body != "api-ok" {
		t.Fatalf("API nach erneutem Start: %d %q", code, body)
	}

	// Erst das Beenden des Dienstes schließt den gemeinsamen Listener.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	calendarDialFails(t, addr)
}

func TestRuntimeHTTPActivationMatrix(t *testing.T) {
	t.Run("beide deaktiviert", func(t *testing.T) {
		addr := calendarFreeAddr(t)
		cfg := testConfig()
		cfg.Name = "http-off"
		cfg.HTTP.Bind = addr
		cfg.Calendar.Enabled = false
		cfg.API.Enabled = false
		rt := startCalendarRuntime(t, &cfg, `
Sub OnStart()
    Dim n = 0
End Sub

Sub OnStop()
End Sub
`)
		calendarDialFails(t, addr)
		if err := rt.APIRoute("GET", "/x", "Status", false); err == nil {
			t.Fatal("APIRoute bei deaktivierter API wurde akzeptiert")
		}
		if err := rt.APIStart(); err == nil {
			t.Fatal("APIStart bei deaktivierter API wurde akzeptiert")
		}
	})

	t.Run("nur Kalender", func(t *testing.T) {
		addr := calendarFreeAddr(t)
		cfg := testConfig()
		cfg.Name = "http-calendar"
		cfg.HTTP.Bind = addr
		cfg.Calendar.Enabled = true
		cfg.API.Enabled = false
		startCalendarRuntime(t, &cfg, `
#use timer

Sub OnStart()
    timer.StartDaily("nur-kalender", "05:00")
End Sub

Sub OnStop()
End Sub
`)
		base := "http://" + addr
		code, body := calendarGet(t, base+"/timer", "")
		if code != http.StatusOK || !strings.Contains(body, "nur-kalender") {
			t.Fatalf("GET /timer: %d %s", code, body)
		}
		if code, _ := calendarGet(t, base+"/health", ""); code != http.StatusNotFound {
			t.Fatalf("/health bei reiner Kalenderaktivierung: %d", code)
		}
	})

	t.Run("nur API", func(t *testing.T) {
		addr := calendarFreeAddr(t)
		cfg := testConfig()
		cfg.Name = "http-api"
		cfg.HTTP.Bind = addr
		cfg.Calendar.Enabled = false
		cfg.API.Enabled = true
		cfg.API.APIKey = "geheim"
		cfg.API.AllowedMethods = []string{"GET", "HEAD"}
		startCalendarRuntime(t, &cfg, `
#use api

Sub OnStart()
    api.Route("GET", "/api/status", "Status", True)
    api.Start()
End Sub

Function Status(req)
    Status = api.Response(200, "api-ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`)
		base := "http://" + addr
		if code, _ := calendarGet(t, base+"/timer", "geheim"); code != http.StatusNotFound {
			t.Fatalf("/timer bei reiner API-Aktivierung: %d, erwartet 404", code)
		}
		if code, _ := calendarGet(t, base+"/api/status", ""); code != http.StatusUnauthorized {
			t.Fatalf("API ohne Token: %d", code)
		}
		code, body := calendarGet(t, base+"/api/status", "geheim")
		if code != http.StatusOK || body != "api-ok" {
			t.Fatalf("GET /api/status: %d %q", code, body)
		}
		if code, _ := calendarGet(t, base+"/health", "geheim"); code != http.StatusOK {
			t.Fatalf("GET /health: %d", code)
		}
	})

	t.Run("beide aktiviert", func(t *testing.T) {
		addr := calendarFreeAddr(t)
		cfg := testConfig()
		cfg.Name = "http-both"
		cfg.HTTP.Bind = addr
		cfg.Calendar.Enabled = true
		cfg.API.Enabled = true
		cfg.API.APIKey = "geheim"
		cfg.API.AllowedMethods = []string{"GET", "HEAD"}
		rt := startCalendarRuntime(t, &cfg, `
#use api, timer

Sub OnStart()
    timer.StartDaily("beide", "05:00")
    api.Route("GET", "/api/status", "Status", True)
End Sub

Function Status(req)
    Status = api.Response(200, "api-ok")
End Function

Sub OnStop()
    api.Stop()
End Sub
`)
		base := "http://" + addr
		if code, _ := calendarGet(t, base+"/timer", ""); code != http.StatusOK {
			t.Fatalf("/timer vor APIStart: %d", code)
		}
		if code, _ := calendarGet(t, base+"/api/status", "geheim"); code != http.StatusNotFound {
			t.Fatalf("/api/status vor APIStart: %d, erwartet 404", code)
		}
		if err := rt.APIStart(); err != nil {
			t.Fatalf("APIStart: %v", err)
		}
		if code, body := calendarGet(t, base+"/api/status", "geheim"); code != http.StatusOK || body != "api-ok" {
			t.Fatalf("API nach APIStart: %d %q", code, body)
		}
		if code, _ := calendarGet(t, base+"/timer", ""); code != http.StatusOK {
			t.Fatalf("/timer nach APIStart: %d", code)
		}
	})
}

func TestRuntimeTimerCalendarRouteReserved(t *testing.T) {
	program := buildProgram(t, `
#use api

Sub OnStart()
    api.Route("GET", "/timer", "Timer")
    api.Start()
End Sub

Function Timer(req)
    Timer = api.Response(200, "timer")
End Function

Sub OnStop()
    api.Stop()
End Sub
`)
	cfg := testConfig()
	cfg.Name = "timer-reserved"
	cfg.Program = program
	cfg.ShutdownTimeout = 3000
	cfg.HTTP.Bind = "127.0.0.1:0"
	cfg.API.Enabled = true
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	err = rt.Start(context.Background())
	if err == nil {
		t.Fatal("Start mit VBB-Route auf /timer wurde akzeptiert")
	}
	if !strings.Contains(err.Error(), `Route "/timer" is reserved by the VBXD Timer calendar`) {
		t.Fatalf("Startfehler nennt den Konflikt nicht: %v", err)
	}
}

func TestRuntimeTimerCalendarSnapshotIsReadOnly(t *testing.T) {
	rt := newTimerRuntime(t)

	if err := rt.TimerStart("interval", 2*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if err := rt.TimerStartOnce("once", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := rt.TimerStartDaily("daily", 6, 30); err != nil {
		t.Fatal(err)
	}
	if err := rt.TimerStartWeekly("weekly", 1, 8, 0); err != nil {
		t.Fatal(err)
	}
	if err := rt.TimerStartMonthly("monthly", 31, 7, 15); err != nil {
		t.Fatal(err)
	}
	if err := rt.TimerStartMonthlyWeekday("mweekday", -1, 5, 22, 0); err != nil {
		t.Fatal(err)
	}

	rt.timersMu.Lock()
	before := len(rt.timers)
	rt.timersMu.Unlock()

	snapshot := rt.timerCalendarSnapshot()

	rt.timersMu.Lock()
	after := len(rt.timers)
	rt.timersMu.Unlock()
	if before != after {
		t.Fatalf("Momentaufnahme verändert die Timerverwaltung: %d -> %d", before, after)
	}
	if len(snapshot) != 6 {
		t.Fatalf("Momentaufnahme enthält %d Timer", len(snapshot))
	}

	byName := make(map[string]timercalendar.Timer)
	for _, timer := range snapshot {
		byName[timer.Name] = timer
		if !timer.Enabled {
			t.Errorf("%s ist in der Momentaufnahme deaktiviert", timer.Name)
		}
	}
	cases := []struct {
		name    string
		kind    timercalendar.Kind
		hour    int
		minute  int
		weekday int
		day     int
		nth     int
	}{
		{"interval", timercalendar.KindInterval, 0, 0, 0, 0, 0},
		{"once", timercalendar.KindOnce, 0, 0, 0, 0, 0},
		{"daily", timercalendar.KindDaily, 6, 30, 0, 0, 0},
		{"weekly", timercalendar.KindWeekly, 8, 0, 1, 0, 0},
		{"monthly", timercalendar.KindMonthly, 7, 15, 0, 31, 0},
		{"mweekday", timercalendar.KindMonthlyWeekday, 22, 0, 5, 0, -1},
	}
	for _, want := range cases {
		got, ok := byName[want.name]
		if !ok {
			t.Errorf("Timer %q fehlt in der Momentaufnahme", want.name)
			continue
		}
		if got.Kind != want.kind || got.Hour != want.hour || got.Minute != want.minute ||
			got.Weekday != want.weekday || got.Day != want.day || got.Nth != want.nth {
			t.Errorf("Momentaufnahme %q = %+v", want.name, got)
		}
	}
	for _, name := range []string{"interval", "once"} {
		if byName[name].Interval <= 0 || byName[name].Anchor.IsZero() {
			t.Errorf("%s: Intervall/Bezugspunkt fehlen: %+v", name, byName[name])
		}
	}

	// Die Momentaufnahme lässt die Zeitpläne unverändert.
	if err := rt.TimerSetEnabled("daily", false); err != nil {
		t.Fatal(err)
	}
	snapshot = rt.timerCalendarSnapshot()
	for _, timer := range snapshot {
		if timer.Name == "daily" && timer.Enabled {
			t.Error("deaktivierter Timer erscheint aktiv")
		}
	}
	if day, hour, minute, err := rt.TimerMonthly("monthly"); err != nil || day != 31 || hour != 7 || minute != 15 {
		t.Fatalf("Monatstimer nach Momentaufnahme verändert: %d %d:%d, %v", day, hour, minute, err)
	}
	if nth, weekday, hour, minute, err := rt.TimerMonthlyWeekday("mweekday"); err != nil || nth != -1 || weekday != 5 || hour != 22 || minute != 0 {
		t.Fatalf("Wochentagstimer nach Momentaufnahme verändert: %d %d %d:%d, %v", nth, weekday, hour, minute, err)
	}
}

// Jede Runtime liefert nur ihre eigenen registrierten Timer; die
// Momentaufnahme führt keine Timer verschiedener Dienste zusammen.
func TestRuntimeTimerCalendarSeparatesRuntimeServices(t *testing.T) {
	rtA := newTimerRuntime(t)
	rtB := newTimerRuntime(t)
	if err := rtA.TimerStartDaily("alpha-only", 6, 0); err != nil {
		t.Fatal(err)
	}
	if err := rtB.TimerStartDaily("beta-only", 7, 0); err != nil {
		t.Fatal(err)
	}

	names := func(timers []timercalendar.Timer) []string {
		out := make([]string, 0, len(timers))
		for _, timer := range timers {
			out = append(out, timer.Name)
		}
		return out
	}
	snapA := names(rtA.timerCalendarSnapshot())
	snapB := names(rtB.timerCalendarSnapshot())
	if len(snapA) != 1 || snapA[0] != "alpha-only" {
		t.Fatalf("Momentaufnahme A = %v", snapA)
	}
	if len(snapB) != 1 || snapB[0] != "beta-only" {
		t.Fatalf("Momentaufnahme B = %v", snapB)
	}
}
