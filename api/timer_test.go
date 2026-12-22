package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"vbx-core/host"
	"vbxd/timercalendar"
)

// fixedTimerNow ist bewusst ein Zeitpunkt am Mittag (UTC), damit der lokale
// Kalendertag in allen üblichen Zeitzonen im Juni 2026 liegt.
func fixedTimerNow() time.Time {
	return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
}

func newTimerTestServer(t *testing.T, timers []timercalendar.Timer, cfg Config) *Server {
	t.Helper()
	cfg.TimerCalendar = func() []timercalendar.Timer { return timers }
	cfg.CalendarEnabled = true
	s := New(cfg, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
		t.Fatal("Timer-Kalender darf keinen VBX-Handler aufrufen")
		return host.APIResponse{}
	})
	s.now = fixedTimerNow
	return s
}

func timerRequest(t *testing.T, s *Server, method, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	return rec
}

func timerPageData(t *testing.T, body string) map[string][]string {
	t.Helper()
	const open = `<script id="timer-data" type="application/json">`
	start := strings.Index(body, open)
	if start < 0 {
		t.Fatalf("Kalenderdaten fehlen im HTML")
	}
	start += len(open)
	end := strings.Index(body[start:], "</script>")
	if end < 0 {
		t.Fatalf("Kalenderdaten sind nicht abgeschlossen")
	}
	var data map[string][]string
	if err := json.Unmarshal([]byte(body[start:start+end]), &data); err != nil {
		t.Fatalf("Kalenderdaten kein JSON: %v", err)
	}
	return data
}

var (
	legendColorRE = regexp.MustCompile(`<span class="legend-item" data-timer="([^"]*)"><span class="swatch" style="background-color:([^"]*)"`)
	markerColorRE = regexp.MustCompile(`class="marker" style="background-color:([^"]*)"`)
)

func legendColors(t *testing.T, body string) map[string]string {
	t.Helper()
	colors := make(map[string]string)
	for _, match := range legendColorRE.FindAllStringSubmatch(body, -1) {
		colors[match[1]] = match[2]
	}
	return colors
}

func dayButton(t *testing.T, body, date string) string {
	t.Helper()
	marker := `data-date="` + date + `"`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("Kalendertag %s fehlt", date)
	}
	end := strings.Index(body[start:], "</button>")
	if end < 0 {
		t.Fatalf("Kalendertag %s ist nicht abgeschlossen", date)
	}
	return body[start : start+end]
}

func TestTimerRouteRegistrationAndReservation(t *testing.T) {
	s := newTestServer(t, Config{CalendarEnabled: true})
	var found Route
	count := 0
	for _, rt := range s.Routes() {
		if rt.Method == http.MethodGet && rt.Path == TimerPath {
			found = rt
			count++
		}
	}
	if count != 1 || found.Source != SourceVBXD || found.kind != routeTimer || found.RequireAuth {
		t.Fatalf("Timer-Systemroute im Register: %+v (Anzahl %d)", found, count)
	}

	// /timer ist wie der Explorer exklusiv und nicht durch die VBB belegbar.
	for _, method := range []string{"GET", "POST", "*"} {
		err := s.Route(method, TimerPath, "Timer", false)
		if err == nil {
			t.Fatalf("%s %s wurde akzeptiert", method, TimerPath)
		}
		if !errors.Is(err, ErrTimerRouteReserved) {
			t.Fatalf("Fehlermeldung für %s %s: %v", method, TimerPath, err)
		}
	}
	for _, path := range []string{"//timer", "/timer/", "///timer//"} {
		if err := s.Route("GET", path, "Timer", false); !errors.Is(err, ErrTimerRouteReserved) {
			t.Fatalf("Pfadvariante %q: %v", path, err)
		}
	}

	// Die Kalenderroute erscheint in der Explorer-Übersicht, die
	// Explorer-Route selbst bleibt dort weiterhin ausgenommen.
	var listed bool
	for _, rt := range s.explorerRoutes() {
		if rt.Method == http.MethodGet && rt.Path == TimerPath && rt.Source == string(SourceVBXD) && rt.Handler == "Timer-Kalender" {
			listed = true
		}
		if rt.Method == http.MethodGet && rt.Path == ExplorerPath {
			t.Fatalf("Explorer-Route erscheint in der eigenen Übersicht: %+v", rt)
		}
	}
	if !listed {
		t.Fatal("Timer-Route fehlt in der Explorer-Übersicht")
	}
}

func TestTimerEndpointSecurity(t *testing.T) {
	timers := []timercalendar.Timer{{Name: "daily", Enabled: true, Kind: timercalendar.KindDaily}}
	base := Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET", "HEAD", "POST"},
	}
	s := newTimerTestServer(t, timers, base)

	// Der Kalender ist nicht an die API-Authentifizierung gebunden: Ein
	// gültiger API-Token ist weder erforderlich noch schädlich.
	if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET %s ohne API-Token: %d", TimerPath, rec.Code)
	}
	if rec := timerRequest(t, s, "GET", TimerPath, "falsch"); rec.Code != http.StatusOK {
		t.Fatalf("GET %s mit ungültigem API-Token: %d", TimerPath, rec.Code)
	}
	rec := timerRequest(t, s, "GET", TimerPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", TimerPath, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("Content-Security-Policy fehlt: %q", csp)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("Sicherheitsheader unvollständig: %v", rec.Header())
	}

	// HEAD liefert keinen Körper.
	rec = timerRequest(t, s, "HEAD", TimerPath, "")
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD %s: %d %q", TimerPath, rec.Code, rec.Body.String())
	}
	// POST ist für die Kalenderroute nicht registriert.
	if rec := timerRequest(t, s, "POST", TimerPath, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("POST %s: %d", TimerPath, rec.Code)
	}

	// api.permissions.read gilt ausschließlich für die API und sperrt den
	// Kalender nicht.
	denyRead := false
	s = newTimerTestServer(t, timers, Config{APIKey: "geheim", AuthEnabled: true, ReadAllowed: &denyRead})
	if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
		t.Fatalf("Kalender trotz api.permissions.read=false: %d", rec.Code)
	}
	// Die gemeinsame Transportprüfung OnAccess gilt dagegen für den
	// gesamten Listener und damit auch für den Kalender.
	s = newTimerTestServer(t, timers, Config{APIKey: "geheim", AuthEnabled: true, AccessCheck: func(string) bool { return false }})
	if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("Kalender trotz OnAccess-Sperre: %d", rec.Code)
	}

	// Bei deaktiviertem Kalender bleibt die Route unsichtbar, auch mit
	// gültigem API-Token und selbst wenn das Routenregister sie vorhält.
	off := New(Config{APIKey: "geheim", AuthEnabled: true, CalendarEnabled: false}, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
		t.Fatal("kein Handler erwartet")
		return host.APIResponse{}
	})
	if rec := timerRequest(t, off, "GET", TimerPath, "geheim"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET %s bei deaktiviertem Kalender: %d", TimerPath, rec.Code)
	}
}

func TestTimerEndpointAndAPIActivationSeparation(t *testing.T) {
	timers := []timercalendar.Timer{{Name: "daily", Enabled: true, Kind: timercalendar.KindDaily}}
	const handlerBody = "api-ok"
	newServer := func(cfg Config, apiActive func() bool) *Server {
		cfg.TimerCalendar = func() []timercalendar.Timer { return timers }
		cfg.CalendarEnabled = true
		cfg.APIActive = apiActive
		s := New(cfg, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
			return host.APIResponse{Status: http.StatusOK, Body: handlerBody}
		})
		if err := s.Route("GET", "/api/status", "Status", true); err != nil {
			t.Fatal(err)
		}
		return s
	}

	t.Run("API authentication protects only API routes", func(t *testing.T) {
		s := newServer(Config{APIKey: "geheim", AuthEnabled: true, AllowedMethods: []string{"GET"}}, nil)
		if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
			t.Fatalf("/timer ohne Token: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", TimerPath, "falsch"); rec.Code != http.StatusOK {
			t.Fatalf("/timer mit falschem Token: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", "/api/status", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("API ohne Token: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", "/api/status", "falsch"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("API mit falschem Token: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", "/api/status", "geheim"); rec.Code != http.StatusOK || rec.Body.String() != handlerBody {
			t.Fatalf("API mit Token: %d %q", rec.Code, rec.Body.String())
		}
		if rec := timerRequest(t, s, "GET", HealthPath, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("/health ohne Token: %d", rec.Code)
		}
	})

	t.Run("API read permission does not restrict calendar", func(t *testing.T) {
		deny := false
		s := newServer(Config{APIKey: "geheim", AuthEnabled: true, ReadAllowed: &deny, AllowedMethods: []string{"GET"}}, nil)
		if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
			t.Fatalf("/timer trotz API-Lesesperre: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", "/api/status", "geheim"); rec.Code != http.StatusForbidden {
			t.Fatalf("API trotz Lesesperre: %d", rec.Code)
		}
	})

	t.Run("API routes follow APIActive independently of calendar", func(t *testing.T) {
		active := false
		s := newServer(Config{AllowedMethods: []string{"GET"}}, func() bool { return active })
		if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
			t.Fatalf("/timer bei inaktiver API: %d", rec.Code)
		}
		for _, path := range []string{"/api/status", HealthPath, ExplorerPath} {
			if rec := timerRequest(t, s, "GET", path, ""); rec.Code != http.StatusNotFound {
				t.Fatalf("%s bei inaktiver API: %d, erwartet 404", path, rec.Code)
			}
		}
		active = true
		for _, path := range []string{"/api/status", HealthPath, ExplorerPath} {
			if rec := timerRequest(t, s, "GET", path, ""); rec.Code != http.StatusOK {
				t.Fatalf("%s bei aktiver API: %d", path, rec.Code)
			}
		}
		if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusOK {
			t.Fatalf("/timer bei aktiver API: %d", rec.Code)
		}
	})

	t.Run("API active without calendar hides timer", func(t *testing.T) {
		s := New(Config{AllowedMethods: []string{"GET"}}, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
			return host.APIResponse{Status: http.StatusOK, Body: handlerBody}
		})
		if err := s.Route("GET", "/api/status", "Status", false); err != nil {
			t.Fatal(err)
		}
		if rec := timerRequest(t, s, "GET", TimerPath, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("/timer bei deaktiviertem Kalender: %d", rec.Code)
		}
		if rec := timerRequest(t, s, "GET", "/api/status", ""); rec.Code != http.StatusOK {
			t.Fatalf("API bei aktivem API-Modus: %d", rec.Code)
		}
	})
}

func TestTimerEndpointRangesAndNavigation(t *testing.T) {
	s := newTimerTestServer(t, []timercalendar.Timer{{Name: "daily", Enabled: true, Kind: timercalendar.KindDaily}}, Config{})

	rec := timerRequest(t, s, "GET", TimerPath, "")
	body := rec.Body.String()
	if got := strings.Count(body, `<article class="month"`); got != 3 {
		t.Fatalf("Standardzeitraum enthält %d Monate", got)
	}
	for _, want := range []string{"Juni 2026", "Juli 2026", "August 2026", "1. Juni 2026", "31. August 2026"} {
		if !strings.Contains(body, want) {
			t.Errorf("Standardansicht enthält %q nicht", want)
		}
	}
	for _, want := range []string{
		`id="nav-prev" href="/timer?view=3&amp;start=2026-03"`,
		`id="nav-next" href="/timer?view=3&amp;start=2026-09"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Navigation %q fehlt", want)
		}
	}

	// Jahreswechsel: November 2026 bis April 2027.
	rec = timerRequest(t, s, "GET", TimerPath+"?view=6&start=2026-11", "")
	body = rec.Body.String()
	if got := strings.Count(body, `<article class="month"`); got != 6 {
		t.Fatalf("6-Monats-Ansicht enthält %d Monate", got)
	}
	for _, want := range []string{"November 2026", "Dezember 2026", "Januar 2027", "April 2027", "1. November 2026", "30. April 2027"} {
		if !strings.Contains(body, want) {
			t.Errorf("6-Monats-Ansicht enthält %q nicht", want)
		}
	}
	for _, want := range []string{
		`id="nav-prev" href="/timer?view=6&amp;start=2026-05"`,
		`id="nav-next" href="/timer?view=6&amp;start=2027-05"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("6-Monats-Navigation %q fehlt", want)
		}
	}

	rec = timerRequest(t, s, "GET", TimerPath+"?view=9&start=2026-11", "")
	if got := strings.Count(rec.Body.String(), `<article class="month"`); got != 9 {
		t.Fatalf("9-Monats-Ansicht enthält %d Monate", got)
	}

	// "Alle" zeigt ein Kalenderjahr und wechselt mit der Navigation das Jahr.
	rec = timerRequest(t, s, "GET", TimerPath+"?view=all&year=2024", "")
	body = rec.Body.String()
	if got := strings.Count(body, `<article class="month"`); got != 12 {
		t.Fatalf("Jahresansicht enthält %d Monate", got)
	}
	for _, want := range []string{"Januar 2024", "Dezember 2024", "Kalenderjahr 2024", `value="2024" selected`} {
		if !strings.Contains(body, want) {
			t.Errorf("Jahresansicht enthält %q nicht", want)
		}
	}
	for _, want := range []string{
		`id="nav-prev" href="/timer?view=all&amp;year=2023"`,
		`id="nav-next" href="/timer?view=all&amp;year=2025"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Jahresnavigation %q fehlt", want)
		}
	}
	// Vergangene und künftige Jahre stehen in der Jahresauswahl.
	for _, want := range []string{`value="2023"`, `value="2025"`, `value="1976"`, `value="2076"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Jahresauswahl enthält %q nicht", want)
		}
	}

	// Unbekannte Parameter fallen auf den Standard zurück.
	rec = timerRequest(t, s, "GET", TimerPath+"?view=quatsch&start=ungültig", "")
	if got := strings.Count(rec.Body.String(), `<article class="month"`); got != 3 {
		t.Fatalf("ungültige Parameter: %d Monate", got)
	}
}

func TestTimerEndpointOccurrencesForAllTimerKinds(t *testing.T) {
	loc := time.Local
	anchor := time.Date(2026, 6, 1, 12, 0, 0, 0, loc)
	timers := []timercalendar.Timer{
		{Name: "daily", Enabled: true, Kind: timercalendar.KindDaily},
		{Name: "weekly", Enabled: true, Kind: timercalendar.KindWeekly, Weekday: 1},
		{Name: "monthly", Enabled: true, Kind: timercalendar.KindMonthly, Day: 15},
		{Name: "first-sunday", Enabled: true, Kind: timercalendar.KindMonthlyWeekday, Nth: 1, Weekday: 7},
		{Name: "last-friday", Enabled: true, Kind: timercalendar.KindMonthlyWeekday, Nth: -1, Weekday: 5},
		{Name: "interval", Enabled: true, Kind: timercalendar.KindInterval, Interval: 7 * 24 * time.Hour, Anchor: anchor},
		{Name: "once-past", Enabled: true, Kind: timercalendar.KindOnce, Interval: time.Hour, Anchor: time.Date(2025, 1, 1, 8, 0, 0, 0, loc)},
		{Name: "disabled", Enabled: false, Kind: timercalendar.KindDaily},
	}
	s := newTimerTestServer(t, timers, Config{})
	rec := timerRequest(t, s, "GET", TimerPath+"?view=3&start=2026-06", "")
	data := timerPageData(t, rec.Body.String())

	contains := func(day, name string) bool {
		for _, got := range data[day] {
			if got == name {
				return true
			}
		}
		return false
	}

	if !contains("2026-06-01", "daily") || !contains("2026-06-01", "weekly") {
		t.Errorf("1. Juni: daily/weekly fehlen (%v)", data["2026-06-01"])
	}
	if contains("2026-06-02", "weekly") {
		t.Errorf("2. Juni ist kein Montag: %v", data["2026-06-02"])
	}
	if !contains("2026-06-15", "monthly") || !contains("2026-07-15", "monthly") {
		t.Errorf("monatlicher 15. fehlt")
	}
	if !contains("2026-06-07", "first-sunday") || !contains("2026-07-05", "first-sunday") {
		t.Errorf("erster Sonntag fehlt")
	}
	if !contains("2026-06-26", "last-friday") || !contains("2026-07-31", "last-friday") {
		t.Errorf("letzter Freitag fehlt")
	}
	if contains("2026-06-27", "last-friday") {
		t.Errorf("27. Juni ist nicht der letzte Freitag")
	}
	// Intervall: erste Ausführung eine Woche nach dem Bezugspunkt.
	if contains("2026-06-01", "interval") || !contains("2026-06-08", "interval") {
		t.Errorf("Intervalltage falsch: %v / %v", data["2026-06-01"], data["2026-06-08"])
	}
	// Einmaliger Timer ohne Lauf im Zeitraum und deaktivierte Timer erscheinen
	// nicht als Ereignis.
	for day, names := range data {
		for _, name := range names {
			if name == "once-past" || name == "disabled" {
				t.Errorf("%s: unerwarteter Timer %q", day, name)
			}
		}
	}
	if strings.Contains(rec.Body.String(), "once-past") || strings.Contains(rec.Body.String(), "disabled") {
		t.Error("Timer ohne Ausführung erscheint in der Ansicht")
	}
	// Tagesdetails enthalten ausschließlich Namen, keine Uhrzeiten.
	for day, names := range data {
		if strings.Contains(strings.Join(names, " "), ":") {
			t.Errorf("%s: Tagesdaten enthalten eine Uhrzeit: %v", day, names)
		}
	}
	// Die Einträge sind nach Timernamen sortiert.
	for day, names := range data {
		for i := 1; i < len(names); i++ {
			if names[i-1] > names[i] {
				t.Errorf("%s: Namen nicht sortiert: %v", day, names)
			}
		}
	}
}

func TestTimerEndpointMultipleTimersAndColors(t *testing.T) {
	timers := []timercalendar.Timer{
		{Name: "zeta", Enabled: true, Kind: timercalendar.KindDaily},
		{Name: "alpha", Enabled: true, Kind: timercalendar.KindDaily},
		{Name: "weekly", Enabled: true, Kind: timercalendar.KindWeekly, Weekday: 1},
	}
	s := newTimerTestServer(t, timers, Config{})

	rec := timerRequest(t, s, "GET", TimerPath+"?view=3&start=2026-06", "")
	body := rec.Body.String()
	colors := legendColors(t, body)
	if len(colors) != 3 {
		t.Fatalf("Legende enthält %d Timer: %v", len(colors), colors)
	}
	if colors["alpha"] == colors["zeta"] || colors["alpha"] == colors["weekly"] || colors["zeta"] == colors["weekly"] {
		t.Fatalf("Timerfarben nicht unterscheidbar: %v", colors)
	}
	// Legendenreihenfolge entspricht der stabilen Sortierung.
	if strings.Index(body, `data-timer="alpha"`) > strings.Index(body, `data-timer="weekly"`) {
		t.Fatal("Legende ist nicht nach Timernamen sortiert")
	}

	// Am 1. Juni laufen alle drei Timer; jeder erhält eine eigene Markierung.
	day := dayButton(t, body, "2026-06-01")
	if got := strings.Count(day, `class="marker"`); got != 3 {
		t.Fatalf("1. Juni: %d Markierungen", got)
	}
	markers := markerColorRE.FindAllStringSubmatch(day, -1)
	seen := make(map[string]bool)
	for _, match := range markers {
		seen[match[1]] = true
	}
	if len(seen) != 3 {
		t.Fatalf("Markierungsfarben nicht eindeutig: %v", markers)
	}
	for name, color := range colors {
		if !seen[color] {
			t.Errorf("Farbe von %q fehlt in den Markierungen", name)
		}
	}

	// Die Farbzuordnung bleibt über Aufrufe und Zeiträume hinweg gleich.
	rec2 := timerRequest(t, s, "GET", TimerPath+"?view=6&start=2026-06", "")
	colors2 := legendColors(t, rec2.Body.String())
	for name, color := range colors {
		if colors2[name] != color {
			t.Errorf("Farbe von %q ändert sich: %q vs %q", name, color, colors2[name])
		}
	}
}

// Jede Dienstinstanz erhält ausschließlich die Momentaufnahme ihrer eigenen
// Timer; eine Kalenderansicht darf keine Timer eines anderen Dienstes zeigen.
func TestTimerEndpointSeparatesServices(t *testing.T) {
	sA := newTimerTestServer(t, []timercalendar.Timer{{Name: "alpha-only", Enabled: true, Kind: timercalendar.KindDaily}}, Config{APIKey: "key-a", AuthEnabled: true})
	sB := newTimerTestServer(t, []timercalendar.Timer{{Name: "beta-only", Enabled: true, Kind: timercalendar.KindDaily}}, Config{APIKey: "key-b", AuthEnabled: true})

	bodyA := timerRequest(t, sA, "GET", TimerPath, "").Body.String()
	if !strings.Contains(bodyA, "alpha-only") || strings.Contains(bodyA, "beta-only") {
		t.Error("Kalender A enthält fremde oder keine eigenen Timer")
	}
	bodyB := timerRequest(t, sB, "GET", TimerPath, "").Body.String()
	if !strings.Contains(bodyB, "beta-only") || strings.Contains(bodyB, "alpha-only") {
		t.Error("Kalender B enthält fremde oder keine eigenen Timer")
	}
	// Auch ein API-Schlüssel des jeweils anderen Dienstes öffnet keinen
	// fremden Kalender: Jede Route liefert ausschließlich ihre eigene
	// Momentaufnahme.
	for name, s := range map[string]*Server{"A": sA, "B": sB} {
		body := timerRequest(t, s, "GET", TimerPath, "key-des-anderen").Body.String()
		if name == "A" && strings.Contains(body, "beta-only") {
			t.Error("Dienst A zeigt Timer von B")
		}
		if name == "B" && strings.Contains(body, "alpha-only") {
			t.Error("Dienst B zeigt Timer von A")
		}
	}
}

func TestTimerEndpointEmptyAndEscaping(t *testing.T) {
	s := newTimerTestServer(t, nil, Config{})
	body := timerRequest(t, s, "GET", TimerPath, "").Body.String()
	if !strings.Contains(body, "Keine Timer im angezeigten Zeitraum.") {
		t.Error("Leerer Kalender nennt keine fehlenden Timer")
	}
	if strings.Contains(body, `class="marker"`) {
		t.Error("Leerer Kalender enthält Markierungen")
	}
	if got := strings.Count(body, `<article class="month"`); got != 3 {
		t.Errorf("Leerer Kalender enthält %d Monate", got)
	}

	// Timernamen mit HTML-Metazeichen werden in HTML und JSON sicher behandelt.
	name := `<b>&"x`
	s = newTimerTestServer(t, []timercalendar.Timer{{Name: name, Enabled: true, Kind: timercalendar.KindDaily}}, Config{})
	rec := timerRequest(t, s, "GET", TimerPath, "")
	body = rec.Body.String()
	if strings.Contains(body, `<b>&"x`) {
		t.Error("Timername wurde unescaped in HTML eingebettet")
	}
	if !strings.Contains(body, "&lt;b&gt;&amp;&#34;x") {
		t.Error("escapter Timername fehlt in der Legende")
	}
	data := timerPageData(t, body)
	if len(data["2026-06-15"]) != 1 || data["2026-06-15"][0] != name {
		t.Fatalf("JSON-Timername = %v", data["2026-06-15"])
	}
}

func TestTimerEndpointLayoutAndResponsiveness(t *testing.T) {
	s := newTimerTestServer(t, nil, Config{})
	body := timerRequest(t, s, "GET", TimerPath, "").Body.String()

	for _, want := range []string{
		`<meta name="viewport" content="width=device-width, initial-scale=1">`,
		`grid-template-columns: repeat(auto-fit, minmax(248px, 1fr))`,
		`grid-template-columns: repeat(7, minmax(0, 1fr))`,
		`grid-auto-rows: 1fr`,
		`align-items: stretch`,
		`@media (max-width: 760px)`,
		`id="view-select"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Layout enthält %q nicht", want)
		}
	}
	// Jeder Monatskasten enthält unabhängig von Monatslänge und Wochentag
	// genau 42 Zellen (sechs Kalenderwochen) und bleibt dadurch gleich hoch.
	months := strings.Split(body, `<article class="month"`)[1:]
	if len(months) != 3 {
		t.Fatalf("Standardansicht enthält %d Monatskästen", len(months))
	}
	for i, month := range months {
		if end := strings.Index(month, `</article>`); end >= 0 {
			month = month[:end]
		}
		cells := strings.Count(month, `data-date="`) + strings.Count(month, `class="day blank"`)
		if cells != 42 {
			t.Errorf("Monatskasten %d enthält %d statt 42 Tageszellen", i+1, cells)
		}
	}
	// Wochen beginnen am Montag; die deutschen Wochentage stehen als
	// Kurzform und als Titel bereit.
	weekdays := []string{"Mo", "Di", "Mi", "Do", "Fr", "Sa", "So"}
	last := -1
	for i, day := range weekdays {
		pos := strings.Index(body, `>`+day+`</span>`)
		if pos < 0 {
			t.Fatalf("Wochentag %s fehlt", day)
		}
		if pos < last {
			t.Fatalf("Wochentage nicht in Montag-bis-Sonntag-Reihenfolge")
		}
		last = pos
		if i == 0 && !strings.Contains(body, `title="Montag"`) {
			t.Error("deutscher Wochentagsname Montag fehlt")
		}
	}
	// Die Jahresauswahl erscheint nur bei "Alle".
	if strings.Contains(body, `id="year-select"`) {
		t.Error("Jahresauswahl erscheint ohne Ansicht Alle")
	}
	body = timerRequest(t, s, "GET", TimerPath+"?view=all&year=2026", "").Body.String()
	if !strings.Contains(body, `id="year-select"`) {
		t.Error("Jahresauswahl fehlt bei Ansicht Alle")
	}
}
