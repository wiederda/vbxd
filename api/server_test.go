package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"vbx-core/host"
)

type nopLogger struct{}

func (nopLogger) Logf(host.Level, string, ...any) {}

func newTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	return New(cfg, nopLogger{}, func(req host.APIRequest, proc string) host.APIResponse {
		return host.APIResponse{Status: 200, Body: proc + ":" + req.Params["id"]}
	})
}

func TestRouteRegistryTracksSourcesAndOverrides(t *testing.T) {
	s := newTestServer(t, Config{})
	routes := s.Routes()
	find := func(list []Route, method, path string) (Route, int) {
		count := 0
		var found Route
		for _, rt := range list {
			if rt.Method == method && rt.Path == path {
				found = rt
				count++
			}
		}
		return found, count
	}

	if rt, count := find(routes, "GET", HealthPath); count != 1 || rt.Source != SourceVBXD || rt.kind != routeHealth {
		t.Fatalf("Health-Systemroute im Register: %+v (Anzahl %d)", rt, count)
	}
	if rt, count := find(routes, "GET", ExplorerPath); count != 1 || rt.Source != SourceVBXD || rt.kind != routeExplorer {
		t.Fatalf("Explorer-Systemroute im Register: %+v (Anzahl %d)", rt, count)
	}

	if err := s.Route("GET", "/api/status", "GetStatus", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("POST", "/api/echo", "Echo", true); err != nil {
		t.Fatal(err)
	}
	routes = s.Routes()
	if rt, count := find(routes, "GET", "/api/status"); count != 1 || rt.Source != SourceVBB || rt.Handler != "GetStatus" {
		t.Fatalf("VBB-Route im Register: %+v (Anzahl %d)", rt, count)
	}
	if rt, count := find(routes, "POST", "/api/echo"); count != 1 || rt.Source != SourceVBB || !rt.RequireAuth {
		t.Fatalf("VBB-POST-Route im Register: %+v (Anzahl %d)", rt, count)
	}
	if err := s.Route("GET", "/status", "Status", false); err != nil {
		t.Fatalf("Route ohne Präfix: %v", err)
	}

	// Die Explorer-Systemroute ist exklusiv und nicht überschreibbar;
	// /health bleibt die einzige gezielte Ausnahme.
	for _, method := range []string{"GET", "POST", "*"} {
		err := s.Route(method, ExplorerPath, "Root", false)
		if err == nil {
			t.Fatalf("%s %s wurde akzeptiert", method, ExplorerPath)
		}
		if !strings.Contains(err.Error(), `Route "/" is reserved by the VBXD API Explorer`) {
			t.Fatalf("Fehlermeldung für %s %s: %v", method, ExplorerPath, err)
		}
	}
	for _, path := range []string{"//", "///"} {
		err := s.Route("GET", path, "Root", false)
		if err == nil {
			t.Fatalf("Root-äquivalenter Pfad %q wurde akzeptiert", path)
		}
		if !strings.Contains(err.Error(), `Route "/" is reserved by the VBXD API Explorer`) {
			t.Fatalf("Fehlermeldung für %q: %v", path, err)
		}
	}
	if rt, count := find(s.Routes(), "GET", ExplorerPath); count != 1 || rt.Source != SourceVBXD || rt.kind != routeExplorer || rt.Handler != "API Explorer" {
		t.Fatalf("Explorer-Systemroute nach Konfliktversuchen verändert: %+v (Anzahl %d)", rt, count)
	}
	if err := s.Route("GET", HealthPath, "GetHealth", true); err != nil {
		t.Fatalf("Healthcheck überschreiben: %v", err)
	}
	if err := s.Route("GET", HealthPath, "Nochmal", false); err == nil {
		t.Fatal("zweite Healthcheck-Registrierung wurde akzeptiert")
	}
	routes = s.Routes()
	if rt, count := find(routes, "GET", HealthPath); count != 1 || rt.Source != SourceVBB || rt.Handler != "GetHealth" || !rt.RequireAuth || rt.kind != routeVBB {
		t.Fatalf("überschriebener Healthcheck im Register: %+v (Anzahl %d)", rt, count)
	}

	// Die Momentaufnahme darf das Register nicht verändern.
	routes[0].Path = "/manipuliert"
	if rt, count := find(s.Routes(), "GET", "/manipuliert"); count != 0 {
		t.Fatalf("Register wurde über die Momentaufnahme verändert: %+v", rt)
	}
}

func TestExplorerRoutesExcludeExplorerRoute(t *testing.T) {
	s := newTestServer(t, Config{})
	if err := s.Route("GET", "/status", "Status", false); err != nil {
		t.Fatal(err)
	}
	hasHealth, hasVBB := false, false
	for _, rt := range s.explorerRoutes() {
		if rt.Method == "GET" && rt.Path == ExplorerPath {
			t.Fatalf("Explorer-Route erscheint in der Übersicht: %+v", rt)
		}
		if rt.Method == "GET" && rt.Path == HealthPath {
			hasHealth = true
		}
		if rt.Method == "GET" && rt.Path == "/status" && rt.Source == string(SourceVBB) {
			hasVBB = true
		}
	}
	if !hasHealth {
		t.Fatal("Health-Route fehlt in der Explorer-Übersicht")
	}
	if !hasVBB {
		t.Fatal("VBB-Route fehlt in der Explorer-Übersicht")
	}
	foundRegistryExplorer := false
	for _, rt := range s.Routes() {
		if rt.Method == "GET" && rt.Path == ExplorerPath && rt.kind == routeExplorer && rt.Source == SourceVBXD {
			foundRegistryExplorer = true
		}
	}
	if !foundRegistryExplorer {
		t.Fatal("Explorer-Route fehlt im zentralen Routenregister")
	}
}

func TestExplorerEndpointUsesRegistryAndSecurity(t *testing.T) {
	accessAllowed := true
	s := New(Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET", "HEAD", "POST"},
		ServiceName:    "mkv-convert",
		StartedAt:      time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC),
		AccessCheck:    func(string) bool { return accessAllowed },
	}, nopLogger{}, func(req host.APIRequest, proc string) host.APIResponse {
		return host.APIResponse{Status: 200, Body: proc}
	})
	if err := s.Route("GET", "/api/status", "GetStatus", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("POST", "/api/echo", "Echo", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", "/api/item/{id}", "GetItem", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", HealthPath, "GetHealth", true); err != nil {
		t.Fatal(err)
	}
	// Ein Routenname mit HTML-Metazeichen muss sicher eingebettet werden.
	if err := s.Route("GET", `/x</script><script>alert(1)</script>`, `Handler"<b>`, false); err != nil {
		t.Fatal(err)
	}

	// Der Explorer unterliegt der Bearer-Authentifizierung.
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, httptest.NewRequest("GET", ExplorerPath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET %s ohne Token: %d", ExplorerPath, rec.Code)
	}

	req := httptest.NewRequest("GET", ExplorerPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", ExplorerPath, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("Content-Security-Policy fehlt: %q", csp)
	}
	body := rec.Body.String()
	if strings.Contains(body, `"path":"/"`) || strings.Contains(body, `"handler":"API Explorer"`) {
		t.Fatal("API-Explorer-Route erscheint in der eigenen Übersicht")
	}
	for _, want := range []string{
		"/api/status", "GetStatus", "/api/echo", "Echo", "/api/item/{id}", "GetItem",
		"GetHealth", "VBXD", "VBB", "method-get", "method-post", "method-put",
		"method-patch", "method-delete", "bearer-token-", "password",
		`id="method-filter"`, `id="route-filter"`, "try-button", "Try it out", "Execute",
		"route-detail", "Testclient", "FastAPI", "requireAuth", "tag-group", "lock-icon",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Explorer-HTML enthält %q nicht", want)
		}
	}
	if strings.Contains(body, "Standard-Healthcheck") {
		t.Fatal("überschriebener Standard-Healthcheck erscheint noch im Explorer")
	}
	if count := strings.Count(body, `"path":"/health"`); count != 1 {
		t.Fatalf("Healthroute erscheint %d-mal im Explorer", count)
	}
	if strings.Contains(body, "localStorage") || strings.Contains(body, "sessionStorage") {
		t.Fatal("Explorer darf Token nicht dauerhaft im Browser speichern")
	}
	if strings.Contains(body, "</script><script>alert(1)") || strings.Contains(body, `Handler"<b>`) {
		t.Fatal("Routendaten wurden unescaped in HTML eingebettet")
	}

	// HEAD liefert keinen Körper.
	req = httptest.NewRequest("HEAD", ExplorerPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD %s: %d %q", ExplorerPath, rec.Code, rec.Body.String())
	}

	// OnAccess und Leserecht gelten auch für den Explorer.
	accessAllowed = false
	req = httptest.NewRequest("GET", ExplorerPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Explorer trotz OnAccess-Sperre: %d", rec.Code)
	}
	accessAllowed = true

	denyRead := false
	s2 := newTestServer(t, Config{APIKey: "geheim", AuthEnabled: true, ReadAllowed: &denyRead})
	req = httptest.NewRequest("GET", ExplorerPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s2.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Explorer ohne Leseberechtigung: %d", rec.Code)
	}
}

func TestMatchPath(t *testing.T) {
	cases := []struct {
		pattern, path string
		ok            bool
		param         string
	}{
		{"/api/status", "/api/status", true, ""},
		{"/api/status", "/api/status/x", false, ""},
		{"/api/item/{id}", "/api/item/42", true, "42"},
		{"/api/item/{id}", "/api/item", false, ""},
		{"/api/*", "/api/a/b", true, ""},
		{"/api/*", "/api", true, ""},
		{"/", "/", true, ""},
	}
	for _, c := range cases {
		params, ok := matchPath(c.pattern, c.path)
		if ok != c.ok {
			t.Errorf("%s vs %s: ok=%v, erwartet %v", c.pattern, c.path, ok, c.ok)
			continue
		}
		if ok && c.param != "" && params["id"] != c.param {
			t.Errorf("%s vs %s: id=%q, erwartet %q", c.pattern, c.path, params["id"], c.param)
		}
	}
}

func TestLookupPrefersSpecificRoute(t *testing.T) {
	s := newTestServer(t, Config{})
	if err := s.Route("*", "/api/*", "Alle", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", "/api/item/{id}", "Item", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", "/api/status", "Status", false); err != nil {
		t.Fatal(err)
	}

	route, params, ok := s.lookup("GET", "/api/status")
	if !ok || route.Handler != "Status" {
		t.Fatalf("exakter Pfad: %+v ok=%v", route, ok)
	}
	route, params, ok = s.lookup("GET", "/api/item/7")
	if !ok || route.Handler != "Item" || params["id"] != "7" {
		t.Fatalf("Parameterpfad: %+v %v ok=%v", route, params, ok)
	}
	route, _, ok = s.lookup("GET", "/api/anderes")
	if !ok || route.Handler != "Alle" {
		t.Fatalf("Platzhalter: %+v ok=%v", route, ok)
	}
}

func TestReadPermission(t *testing.T) {
	deny := false
	allow := true

	s := newTestServer(t, Config{ReadAllowed: &deny})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("POST", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	do := func(method string) int {
		rec := httptest.NewRecorder()
		s.serveHTTP(rec, httptest.NewRequest(method, "/x", nil))
		return rec.Code
	}
	if code := do("GET"); code != http.StatusForbidden {
		t.Fatalf("GET ohne Leseberechtigung: %d", code)
	}
	if code := do("HEAD"); code != http.StatusForbidden {
		t.Fatalf("HEAD ohne Leseberechtigung: %d", code)
	}
	if code := do("OPTIONS"); code != http.StatusNoContent {
		t.Fatalf("OPTIONS ist protokollbedingt erlaubt: %d", code)
	}
	if code := do("POST"); code != http.StatusOK {
		t.Fatalf("POST darf nicht an der Leseberechtigung scheitern: %d", code)
	}

	s = newTestServer(t, Config{ReadAllowed: &allow})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if code := do("GET"); code != http.StatusOK {
		t.Fatalf("GET mit Leseberechtigung: %d", code)
	}
}

// TestTokenNeverTreatedAnonym prüft, dass ein mitgesendeter Token auch bei
// deaktivierter globaler Authentifizierung geprüft wird.
func TestTokenNeverTreatedAnonym(t *testing.T) {
	s := newTestServer(t, Config{})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Authorization", "Bearer falsch")
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ungültiger Token wurde als anonym behandelt: %d", rec.Code)
	}

	req = httptest.NewRequest("GET", "/x", nil)
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Anfrage ohne Token: %d", rec.Code)
	}
}

func TestServerAuthMethodsAndBodyLimit(t *testing.T) {
	s := newTestServer(t, Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET", "HEAD", "OPTIONS", "POST"},
		MaxBodyBytes:   4,
	})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", "/privat", "Privat", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("POST", "/x", "X", false); err != nil {
		t.Fatal(err)
	}

	do := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.serveHTTP(rec, req)
		return rec
	}

	// Lesende Methoden sind ohne Token erlaubt.
	req := httptest.NewRequest("GET", "/x", nil)
	if rec := do(req); rec.Code != http.StatusOK {
		t.Fatalf("anonymes GET: %d", rec.Code)
	}

	// Ein mitgesendeter ungültiger Token wird immer abgelehnt.
	req = httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Authorization", "Bearer falsch")
	if rec := do(req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET mit ungültigem Token: %d", rec.Code)
	}

	// Schreibende Methoden benötigen einen gültigen Token.
	req = httptest.NewRequest("POST", "/x", nil)
	if rec := do(req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST ohne Token: %d", rec.Code)
	}

	req = httptest.NewRequest("POST", "/x", strings.NewReader("ok"))
	req.Header.Set("Authorization", "Bearer geheim")
	if rec := do(req); rec.Code != http.StatusOK {
		t.Fatalf("POST mit Bearer: %d %s", rec.Code, rec.Body.String())
	}

	// Einzelne GET-Routen können ausdrücklich geschützt werden.
	req = httptest.NewRequest("GET", "/privat", nil)
	if rec := do(req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("geschütztes GET ohne Token: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/privat", nil)
	req.Header.Set("X-API-Key", "geheim")
	if rec := do(req); rec.Code != http.StatusOK {
		t.Fatalf("geschütztes GET mit Token: %d", rec.Code)
	}

	// OPTIONS ist ohne Token erlaubt und nennt die erlaubten Methoden.
	req = httptest.NewRequest("OPTIONS", "/x", nil)
	rec := do(req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS: %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
		t.Fatalf("OPTIONS Allow: %q", allow)
	}

	req = httptest.NewRequest("DELETE", "/x", nil)
	req.Header.Set("X-API-Key", "geheim")
	if rec := do(req); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("nicht erlaubte Methode: %d", rec.Code)
	}

	req = httptest.NewRequest("POST", "/x", strings.NewReader("zu lang"))
	req.Header.Set("X-API-Key", "geheim")
	if rec := do(req); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("zu großer Body: %d", rec.Code)
	}
}

func TestServerAuthDisabledIgnoresKey(t *testing.T) {
	s := newTestServer(t, Config{APIKey: "geheim"})
	if err := s.Route("POST", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/x", strings.NewReader("ok"))
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Authentifizierung deaktiviert: %d", rec.Code)
	}
}

func TestServerHeadFallsBackToGet(t *testing.T) {
	s := newTestServer(t, Config{AllowedMethods: []string{"GET", "HEAD"}})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("HEAD", "/x", nil)
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD ohne eigene Route: %d", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:54321":          "127.0.0.1",
		"[::1]:8080":               "::1",
		"[::ffff:192.168.1.2]:443": "192.168.1.2",
		"203.0.113.9":              "203.0.113.9",
		"[2001:db8::1]:443":        "2001:db8::1",
	}
	for in, want := range cases {
		if got := clientIP(in); got != want {
			t.Errorf("clientIP(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestServerAccessCheck(t *testing.T) {
	calls := 0
	s := New(Config{
		AllowedMethods: []string{"GET"},
		AccessCheck: func(ip string) bool {
			return ip != "203.0.113.9"
		},
	}, nopLogger{}, func(req host.APIRequest, proc string) host.APIResponse {
		calls++
		return host.APIResponse{Status: 200, Body: "ok"}
	})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}

	do := func(remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/x", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		s.serveHTTP(rec, req)
		return rec
	}

	if rec := do("203.0.113.9:1234"); rec.Code != http.StatusForbidden {
		t.Fatalf("gesperrte IP: %d", rec.Code)
	}
	if calls != 0 {
		t.Fatalf("Handler wurde trotz Sperre aufgerufen")
	}
	if rec := do("127.0.0.1:1234"); rec.Code != http.StatusOK {
		t.Fatalf("erlaubte IP: %d", rec.Code)
	}
	if calls != 1 {
		t.Fatalf("Handler-Aufrufe: %d", calls)
	}
}

func TestServerWildcardMethodRequiresAuthForWrites(t *testing.T) {
	s := newTestServer(t, Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET", "POST"},
	})
	if err := s.Route("*", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	do := func(method, token string) int {
		req := httptest.NewRequest(method, "/x", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.serveHTTP(rec, req)
		return rec.Code
	}

	// Die Platzhaltermethode ändert nichts an der methodenbezogenen
	// Authentifizierung: GET bleibt anonym, POST benötigt einen Token.
	if code := do("GET", ""); code != http.StatusOK {
		t.Fatalf("anonymes GET über *-Route: %d", code)
	}
	if code := do("POST", ""); code != http.StatusUnauthorized {
		t.Fatalf("POST über *-Route ohne Token: %d", code)
	}
	if code := do("POST", "geheim"); code != http.StatusOK {
		t.Fatalf("POST über *-Route mit Token: %d", code)
	}
}

func TestHealthEndpoint(t *testing.T) {
	start := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	accessCalls := 0
	s := New(Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET", "HEAD", "POST"},
		ServiceName:    "mkv-convert",
		StartedAt:      start,
		AccessCheck: func(string) bool {
			accessCalls++
			return true
		},
	}, nopLogger{}, func(req host.APIRequest, proc string) host.APIResponse {
		t.Fatalf("Standard-Healthcheck darf keinen VBX-Handler aufrufen: %s", proc)
		return host.APIResponse{}
	})
	s.now = func() time.Time { return start.Add(time.Hour) }

	// Die Systemroute unterliegt der Bearer-Authentifizierung.
	req := httptest.NewRequest("GET", HealthPath, nil)
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET %s ohne Token: %d", HealthPath, rec.Code)
	}
	if accessCalls != 1 {
		t.Fatalf("OnAccess muss vor der Tokenprüfung laufen: %d", accessCalls)
	}

	// Mit gültigem Token liefert der Standard-Healthcheck JSON mit Basisdaten.
	req = httptest.NewRequest("GET", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", HealthPath, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("Health-Body kein JSON: %v (%q)", err, rec.Body.String())
	}
	if got["status"] != "ok" || got["service"] != "mkv-convert" ||
		got["started"] != "2026-12-15T08:00:00Z" || got["uptime"] != "1h 0m" {
		t.Fatalf("Health-Body = %v", got)
	}
	if _, ok := got["reason"]; ok {
		t.Fatalf("ok-Antwort enthält unerwartet reason: %v", got)
	}

	// HEAD ist über die GET-Route erlaubt und liefert keinen Körper.
	req = httptest.NewRequest("HEAD", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD %s: %d", HealthPath, rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD-Body = %q", rec.Body.String())
	}

	// Eine nicht registrierte Methode verhält sich wie bei anderen Routen.
	req = httptest.NewRequest("POST", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST %s: %d", HealthPath, rec.Code)
	}
	if accessCalls != 4 {
		t.Fatalf("OnAccess-Aufrufe: %d", accessCalls)
	}
}

func TestHealthEndpointSecurityAndNotOK(t *testing.T) {
	allow := false
	deny := true
	s := New(Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET"},
		ReadAllowed:    &allow,
		ServiceName:    "dienst",
		StartedAt:      time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC),
	}, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
		t.Fatal("Standard-Healthcheck darf keinen VBX-Handler aufrufen")
		return host.APIResponse{}
	})
	req := httptest.NewRequest("GET", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ohne Leserecht: %d", rec.Code)
	}

	s = New(Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET"},
		AccessCheck:    func(string) bool { return false },
	}, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
		t.Fatal("gesperrter Zugriff darf keinen Handler aufrufen")
		return host.APIResponse{}
	})
	req = httptest.NewRequest("GET", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("durch OnAccess abgelehnt: %d", rec.Code)
	}

	s = New(Config{
		APIKey:         "geheim",
		AuthEnabled:    true,
		AllowedMethods: []string{"GET"},
		ReadAllowed:    &deny,
		HealthCheck: func() (bool, string) {
			return false, "Database connection failed"
		},
	}, nopLogger{}, func(host.APIRequest, string) host.APIResponse {
		t.Fatal("Standard-Healthcheck darf keinen VBX-Handler aufrufen")
		return host.APIResponse{}
	})
	req = httptest.NewRequest("GET", HealthPath, nil)
	req.Header.Set("Authorization", "Bearer geheim")
	rec = httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("notok: %d", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "notok" || got["reason"] != "Database connection failed" {
		t.Fatalf("notok-Body = %v", got)
	}
	if _, ok := got["error"]; ok {
		t.Fatalf("error darf nicht als Statuswert/Feld eingeführt werden: %v", got)
	}
}

func TestHealthEndpointDoesNotLeakErrorStatus(t *testing.T) {
	s := newTestServer(t, Config{HealthCheck: func() (bool, string) { return false, "" }})
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, httptest.NewRequest("GET", HealthPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("notok ohne reason: %d", rec.Code)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["status"] != "notok" {
		t.Fatalf("status = %v", got["status"])
	}
	if _, ok := got["reason"]; ok {
		t.Fatalf("leerer reason sollte entfallen: %v", got)
	}
}

func TestHealthOverrideAndRouteCollisions(t *testing.T) {
	s := newTestServer(t, Config{})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Route("GET", "/x", "Y", false); err == nil {
		t.Fatal("doppelte Route GET /x wurde stillschweigend überschrieben")
	}
	if err := s.Route("POST", "/x", "Y", false); err != nil {
		t.Fatalf("andere Methode desselben Pfads muss erlaubt sein: %v", err)
	}

	// Die interne Systemroute /health darf gezielt überschrieben werden.
	if err := s.Route("GET", HealthPath, "GetHealth", false); err != nil {
		t.Fatalf("Überschreiben von %s: %v", HealthPath, err)
	}
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, httptest.NewRequest("GET", HealthPath, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "GetHealth:" {
		t.Fatalf("überschriebener Healthcheck: %d %q", rec.Code, rec.Body.String())
	}
	if err := s.Route("GET", HealthPath, "Nochmal", false); err == nil {
		t.Fatal(" zweite Registrierung von /health wurde nicht abgelehnt")
	}
}

func TestHealthEndpointOverHTTP(t *testing.T) {
	s := newTestServer(t, Config{
		Bind:        "127.0.0.1:0",
		ServiceName: "http-dienst",
		StartedAt:   time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC),
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_ = s.Stop(ctx)
	}()

	s.mu.RLock()
	addr := s.ln.Addr().String()
	s.mu.RUnlock()

	resp, err := http.Get("http://" + addr + HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", HealthPath, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("Health-Body kein JSON: %v (%q)", err, body)
	}
	if got["status"] != "ok" || got["service"] != "http-dienst" {
		t.Fatalf("Health-Body = %v", got)
	}
	if _, ok := got["started"].(string); !ok {
		t.Fatalf("started fehlt: %v", got)
	}
	if _, err := time.Parse(time.RFC3339, got["started"].(string)); err != nil {
		t.Fatalf("started nicht RFC3339: %v", err)
	}
	if _, ok := got["uptime"].(string); !ok {
		t.Fatalf("uptime fehlt: %v", got)
	}
}

func TestServerUnknownRouteNotFound(t *testing.T) {
	s := newTestServer(t, Config{AllowedMethods: []string{"GET"}})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/gibt-es-nicht", nil)
	rec := httptest.NewRecorder()
	s.serveHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unbekannte Route: %d", rec.Code)
	}
}

func TestServerStartStop(t *testing.T) {
	s := newTestServer(t, Config{Bind: "127.0.0.1:0"})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	if !s.Started() {
		t.Fatal("Server meldet nicht gestartet")
	}
	if err := s.Start(); err == nil {
		t.Fatal("zweiter Start wurde akzeptiert")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Started() {
		t.Fatal("Server meldet nach Stop noch gestartet")
	}
}

func stopTestServer(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func TestServerStartRejectsOccupiedPort(t *testing.T) {
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := blocker.Addr().String()
	s := newTestServer(t, Config{Bind: addr})

	if err := s.Start(); err == nil {
		stopTestServer(t, s)
		t.Fatal("Start mit belegtem TCP-Port wurde akzeptiert")
	}
	if s.Started() {
		t.Fatal("fehlgeschlagener Start meldet Started")
	}
	s.mu.RLock()
	ln, srv := s.ln, s.srv
	s.mu.RUnlock()
	if ln != nil || srv != nil {
		t.Fatal("fehlgeschlagener Start hinterlässt Listener oder Serverzustand")
	}

	// Nach Freigabe des Ports muss derselbe Server sauber starten können.
	if err := blocker.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("Start nach Freigabe des Ports: %v", err)
	}
	if !s.Started() {
		t.Fatal("Server meldet nach erfolgreichem Start nicht Started")
	}
	stopTestServer(t, s)
}

func TestServerStartRejectsInvalidTLS(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, []byte("kein Zertifikat"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte("kein Schlüssel"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr := freeTCPAddr(t)
	s := newTestServer(t, Config{Bind: addr, TLSCert: certFile, TLSKey: keyFile})

	err := s.Start()
	if err == nil {
		stopTestServer(t, s)
		t.Fatal("Start mit ungültigem TLS-Zertifikat wurde akzeptiert")
	}
	if !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("Startfehler nennt TLS nicht: %v", err)
	}
	if s.Started() {
		t.Fatal("ungültiges TLS-Zertifikat meldet Started")
	}
	s.mu.RLock()
	ln, srv := s.ln, s.srv
	s.mu.RUnlock()
	if ln != nil || srv != nil {
		t.Fatal("TLS-Fehler hinterlässt Listener oder Serverzustand")
	}
	// Der Port darf durch den fehlgeschlagenen Start nicht belegt bleiben.
	probe, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Port nach fehlgeschlagenem TLS-Start noch belegt: %v", err)
	}
	probe.Close()
}

func TestServerStartRejectsMismatchedTLSKey(t *testing.T) {
	certFile, _ := writeServerTestCertificate(t)
	_, otherKeyFile := writeServerTestCertificate(t)
	addr := freeTCPAddr(t)
	s := newTestServer(t, Config{Bind: addr, TLSCert: certFile, TLSKey: otherKeyFile})

	err := s.Start()
	if err == nil {
		stopTestServer(t, s)
		t.Fatal("Start mit nicht passendem TLS-Schlüssel wurde akzeptiert")
	}
	if s.Started() {
		t.Fatal("nicht passender Schlüssel meldet Started")
	}
	s.mu.RLock()
	ln, srv := s.ln, s.srv
	s.mu.RUnlock()
	if ln != nil || srv != nil {
		t.Fatal("TLS-Schlüsselfehler hinterlässt Listener oder Serverzustand")
	}
}

func TestServerStartWithTLS(t *testing.T) {
	certFile, keyFile := writeServerTestCertificate(t)
	s := newTestServer(t, Config{Bind: "127.0.0.1:0", TLSCert: certFile, TLSKey: keyFile})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("Start mit gültigem TLS: %v", err)
	}
	defer stopTestServer(t, s)

	s.mu.RLock()
	addr := s.ln.Addr().String()
	s.mu.RUnlock()
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			// Das Testzertifikat ist selbstsigniert.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
	resp, err := client.Get("https://" + addr + "/x")
	if err != nil {
		t.Fatalf("HTTPS GET: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "X:" {
		t.Fatalf("HTTPS-Antwort = %d %q", resp.StatusCode, body)
	}
}

func TestServerStartStopCycles(t *testing.T) {
	addr := freeTCPAddr(t)
	s := newTestServer(t, Config{Bind: addr})
	if err := s.Route("GET", "/x", "X", false); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	for cycle := 1; cycle <= 3; cycle++ {
		if err := s.Start(); err != nil {
			t.Fatalf("Zyklus %d Start: %v", cycle, err)
		}
		if !s.Started() {
			t.Fatalf("Zyklus %d: Server meldet nicht Started", cycle)
		}
		resp, err := client.Get("http://" + addr + "/x")
		if err != nil {
			stopTestServer(t, s)
			t.Fatalf("Zyklus %d GET: %v", cycle, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			stopTestServer(t, s)
			t.Fatalf("Zyklus %d GET-Status = %d", cycle, resp.StatusCode)
		}
		stopTestServer(t, s)
		if s.Started() {
			t.Fatalf("Zyklus %d: Server meldet nach Stop noch Started", cycle)
		}
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			t.Fatalf("Zyklus %d: Port nach Stop noch erreichbar", cycle)
		}
	}
}

func TestFailedStartsLeaveNoListenerOrServerGoroutines(t *testing.T) {
	certFile, _ := writeServerTestCertificate(t)
	_, mismatchedKey := writeServerTestCertificate(t)
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	occupied := blocker.Addr().String()
	invalidTLSAddr := freeTCPAddr(t)

	before := runtime.NumGoroutine()
	for i := 0; i < 20; i++ {
		cases := []Config{
			{Bind: occupied},
			{Bind: invalidTLSAddr, TLSCert: certFile, TLSKey: mismatchedKey},
		}
		for _, cfg := range cases {
			s := newTestServer(t, cfg)
			if err := s.Start(); err == nil {
				stopTestServer(t, s)
				t.Fatal("fehlgeschlagener Start wurde akzeptiert")
			}
			if s.Started() {
				t.Fatal("fehlgeschlagener Start meldet Started")
			}
			s.mu.RLock()
			ln, srv := s.ln, s.srv
			s.mu.RUnlock()
			if ln != nil || srv != nil {
				t.Fatal("fehlgeschlagener Start hinterlässt Listener oder Serverzustand")
			}
		}
	}
	// Kurz auf eventuelle Aufräum-Goroutinen warten; ein fehlgeschlagener
	// Start darf keine Server-Goroutine erzeugen.
	deadline := time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("Goroutinen nach fehlgeschlagenen Starts: vorher %d, nachher %d", before, after)
	}
	// Der Port des TLS-Fehlers muss frei geblieben sein.
	probe, err := net.Listen("tcp", invalidTLSAddr)
	if err != nil {
		t.Fatalf("Port nach fehlgeschlagenen TLS-Starts belegt: %v", err)
	}
	probe.Close()
}

func writeServerTestCertificate(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
