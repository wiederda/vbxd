// Package api implementiert den HTTP-Server der VBXD-Runtime.
//
// Der Server ist eine Runtime-Funktion und nicht an den Dienstbetrieb
// gebunden. Endpunkte werden von VBX-Prozeduren bedient; die Zuordnung
// Methode/Pfad -> Prozedurname verwaltet die Runtime.
package api

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"vbx-core/host"
	"vbxd/timercalendar"
)

// Config ist die Serverkonfiguration; die Runtime setzt sie aus vbxd.Config
// zusammen (gemeinsame HTTP-Adresse http.bind, API- und Kalenderfreigaben).
type Config struct {
	Bind           string
	APIKey         string
	AuthEnabled    bool
	TLSCert        string
	TLSKey         string
	AllowedMethods []string
	MaxBodyBytes   int
	// AccessCheck ist die optionale IP-Zugriffskontrolle. nil bedeutet:
	// keine zusätzliche Einschränkung. Die Funktion erhält die IP-Adresse
	// des Aufrufers ohne Port.
	AccessCheck func(ip string) bool
	// ReadAllowed steuert, ob GET- und HEAD-Anfragen ausgeführt werden
	// dürfen. nil bedeutet: ja (Standard). Die Berechtigung stammt aus der
	// Dienstkonfiguration und ist von der Authentifizierung unabhängig.
	ReadAllowed *bool
	// ServiceName ist der Name des installierten Dienstes für den internen
	// Standard-Healthcheck.
	ServiceName string
	// StartedAt ist der Startzeitpunkt des Dienstes für den internen
	// Standard-Healthcheck.
	StartedAt time.Time
	// HealthCheck liefert den Betriebszustand des Dienstes. nil bedeutet
	// betriebsbereit. Bei false wird notok mit HTTP 503 und optional reason
	// geliefert.
	HealthCheck func() (ok bool, reason string)
	// TimerCalendar liefert eine lesende Momentaufnahme der registrierten
	// Timer dieses Dienstes. nil bedeutet: keine Timer.
	TimerCalendar func() []timercalendar.Timer
	// CalendarEnabled aktiviert die Timer-Kalenderroute /timer unabhängig von
	// der programmatischen API.
	CalendarEnabled bool
	// APIActive meldet, ob die API-Routen (einschließlich /health und API
	// Explorer) freigegeben sind. nil bedeutet: aktiv (direkte
	// Serververwendung in Tests).
	APIActive func() bool
}

// Logger ist die minimale Protokollschnittstelle.
type Logger interface {
	Logf(level host.Level, format string, args ...any)
}

// HealthPath ist der Pfad des automatisch von VBXD registrierten
// Standard-Healthchecks. Die Route ist eine interne Systemroute und kann
// gezielt durch die VBB über Route ersetzt werden. Sie unterliegt denselben
// Sicherheitsregeln wie alle anderen API-Routen.
const HealthPath = "/health"

// ExplorerPath ist der Pfad des automatisch von VBXD registrierten API
// Explorers. Die Route kann nicht durch die VBB überschrieben werden.
const ExplorerPath = "/"

// TimerPath ist der Pfad der automatisch von VBXD registrierten
// Timer-Kalenderansicht. Die Route kann nicht durch die VBB überschrieben
// werden.
const TimerPath = "/timer"

// ErrExplorerRouteReserved meldet den Versuch, die Root-Route "/" durch eine
// VBB-Route zu belegen. Die Route ist ausschließlich dem API Explorer
// vorbehalten.
var ErrExplorerRouteReserved = errors.New(`Route "/" is reserved by the VBXD API Explorer.`)

// ErrTimerRouteReserved meldet den Versuch, den Pfad "/timer" durch eine
// VBB-Route zu belegen. Die Route ist ausschließlich der VBXD-Kalenderansicht
// vorbehalten.
var ErrTimerRouteReserved = errors.New(`Route "/timer" is reserved by the VBXD Timer calendar.`)

// RouteSource kennzeichnet die Herkunft einer Route im zentralen
// Routenregister.
type RouteSource string

const (
	// SourceVBXD kennzeichnet eine interne VBXD-Systemroute.
	SourceVBXD RouteSource = "VBXD"
	// SourceVBB kennzeichnet eine von der VBB über api.Route registrierte Route.
	SourceVBB RouteSource = "VBB"
)

type routeKind uint8

const (
	routeVBB routeKind = iota
	routeHealth
	routeExplorer
	routeTimer
)

// Route ist ein Eintrag im zentralen Routenregister. Das Register ist die
// einzige Quelle für HTTP-Routing, Systemrouten und API Explorer.
type Route struct {
	Method      string      `json:"method"`
	Path        string      `json:"path"`
	Handler     string      `json:"handler"`
	Source      RouteSource `json:"source"`
	RequireAuth bool        `json:"-"`
	// kind unterscheidet interne Systemrouten von gewöhnlichen VBX-Handlern.
	kind routeKind
}

// Server ist der HTTP-Server. Er kann Endpunkte auch vor dem Start aufnehmen.
type Server struct {
	cfg     Config
	log     Logger
	handler func(host.APIRequest, string) host.APIResponse
	// allowedMethods wird einmal beim Erstellen normalisiert. Die HTTP-Anfrage
	// läuft dadurch nicht bei jeder Prüfung die konfigurierte Liste durch.
	allowedMethods map[string]struct{}

	mu      sync.RWMutex
	routes  []Route
	srv     *http.Server
	ln      net.Listener
	started bool

	// now ist ein Testhaken für die Berechnung von uptime.
	now func() time.Time
}

// New erstellt einen Server. handler wird für jede passende Anfrage mit dem
// Namen der zugeordneten VBX-Prozedur aufgerufen und muss eine Antwort liefern.
func New(cfg Config, log Logger, handler func(host.APIRequest, string) host.APIResponse) *Server {
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	if len(cfg.AllowedMethods) == 0 {
		cfg.AllowedMethods = []string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"}
	}
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "vbxd"
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now()
	}
	allowedMethods := make(map[string]struct{}, len(cfg.AllowedMethods))
	for _, method := range cfg.AllowedMethods {
		allowedMethods[strings.ToUpper(strings.TrimSpace(method))] = struct{}{}
	}
	s := &Server{cfg: cfg, log: log, handler: handler, now: time.Now, allowedMethods: allowedMethods}
	// Die interne Systemroute für den Healthcheck wird immer angelegt. Sie ist
	// standardmäßig durch die globale Authentifizierung geschützt und kann nur
	// gezielt über Route ersetzt werden.
	s.routes = append(s.routes, Route{
		Method:      http.MethodGet,
		Path:        HealthPath,
		Handler:     "Standard-Healthcheck",
		Source:      SourceVBXD,
		RequireAuth: true,
		kind:        routeHealth,
	})
	// Der API Explorer wird zusammen mit der API aktiviert und ist eine
	// interne Systemroute. Wie der Healthcheck unterliegt er den normalen
	// API-Sicherheitsregeln.
	s.routes = append(s.routes, Route{
		Method:      http.MethodGet,
		Path:        ExplorerPath,
		Handler:     "API Explorer",
		Source:      SourceVBXD,
		RequireAuth: true,
		kind:        routeExplorer,
	})
	// Die Timer-Kalenderansicht ist eine unabhängig von der API aktivierbare
	// interne Systemroute. Sie unterliegt nicht der API-Authentifizierung und
	// nicht api.permissions.read, sondern der gemeinsamen Transportprüfung
	// (Bind-Adresse/OnAccess) und eigenen Sicherheitsheadern.
	s.routes = append(s.routes, Route{
		Method:      http.MethodGet,
		Path:        TimerPath,
		Handler:     "Timer-Kalender",
		Source:      SourceVBXD,
		RequireAuth: false,
		kind:        routeTimer,
	})
	return s
}

// Route registriert einen Endpunkt im zentralen Routenregister. Doppelte
// Registrierungen werden abgelehnt; eine bereits vorhandene Route wird nicht
// stillschweigend überschrieben. Ausnahme ist der interne Standard-Healthcheck:
// Die Systemroute GET /health darf durch die VBB gezielt ersetzt werden.
// requireAuth erzwingt einen gültigen Token auch für lesende Methoden wie GET
// und HEAD.
func (s *Server) Route(method, path, handlerName string, requireAuth bool) error {
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	if method == "" || path == "" || handlerName == "" {
		return errors.New("Methode, Pfad und Handler müssen gesetzt sein")
	}
	if !strings.HasPrefix(path, "/") {
		return errors.New("Pfad muss mit '/' beginnen")
	}
	// Die Root-Route "/" ist ausschließlich dem API Explorer vorbehalten.
	// Die Prüfung gilt unabhängig von der Methode und auch für gleichwertige
	// Schreibweisen wie "//", damit die Route nicht durch eine VBB-Registrierung
	// beansprucht werden kann.
	if len(splitPath(path)) == 0 {
		return ErrExplorerRouteReserved
	}
	// Der Pfad /timer ist exklusiv der VBXD-Kalenderansicht vorbehalten.
	if isTimerPath(path) {
		return ErrTimerRouteReserved
	}
	if method != "*" {
		if !s.methodAllowed(method) {
			return fmt.Errorf("Methode %s ist nicht erlaubt", method)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.routes {
		if s.routes[i].Method == method && s.routes[i].Path == path {
			if s.routes[i].kind == routeExplorer && s.routes[i].Source == SourceVBXD {
				return ErrExplorerRouteReserved
			}
			if s.routes[i].kind == routeTimer && s.routes[i].Source == SourceVBXD {
				return ErrTimerRouteReserved
			}
			if s.routes[i].kind != routeHealth || s.routes[i].Source != SourceVBXD {
				return fmt.Errorf("Route %s %s ist bereits registriert", method, path)
			}
			// Die Überschreibung des internen Healthchecks ist die einzige
			// zulässige Ersetzung einer vorhandenen Route. Der Eintrag wird
			// ersetzt, damit die Route im Register nur einmal vorkommt.
			s.routes[i] = Route{
				Method:      method,
				Path:        path,
				Handler:     handlerName,
				Source:      SourceVBB,
				RequireAuth: requireAuth,
				kind:        routeVBB,
			}
			return nil
		}
	}
	s.routes = append(s.routes, Route{
		Method:      method,
		Path:        path,
		Handler:     handlerName,
		Source:      SourceVBB,
		RequireAuth: requireAuth,
		kind:        routeVBB,
	})
	return nil
}

// Routes liefert eine Momentaufnahme des zentralen Routenregisters. Die
// Einträge sind in Registrierungsreihenfolge sortiert; die zurückgegebene
// Liste kann vom Aufrufer verändert werden, ohne das Register zu beeinflussen.
func (s *Server) Routes() []Route {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Route, len(s.routes))
	copy(out, s.routes)
	return out
}

// Start öffnet die Bind-Adresse und bedient Anfragen in einer Goroutine.
//
// Bei aktiviertem TLS werden Zertifikat und privater Schlüssel vor dem
// erfolgreichen Rückkehren synchron geladen und validiert. Ein ungültiges
// Paar führt daher zu einem Startfehler, bevor Listener oder Goroutine
// angelegt werden; die eigentliche Serverausführung bleibt asynchron.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return errors.New("HTTP-Server läuft bereits")
	}
	var tlsConfig *tls.Config
	if s.cfg.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(s.cfg.TLSCert, s.cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("TLS-Zertifikat oder Schlüssel konnte nicht geladen werden: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}
	ln, err := net.Listen("tcp", s.cfg.Bind)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          nil,
		TLSConfig:         tlsConfig,
	}
	s.ln = ln
	s.srv = srv
	s.started = true
	scheme := "http"
	if s.cfg.TLSCert != "" {
		scheme = "https"
	}
	s.log.Logf(host.LevelInfo, "HTTP-API lauscht auf %s://%s", scheme, ln.Addr())
	if addr, ok := ln.Addr().(*net.TCPAddr); ok && !addr.IP.IsLoopback() && s.cfg.APIKey == "" {
		// Die Standardbindung ist localhost. Wer bewusst im Netzwerk
		// lauscht, soll wenigstens einen Hinweis im Protokoll finden.
		s.log.Logf(host.LevelWarning, "HTTP-API ist ohne API-Schlüssel im Netzwerk erreichbar (%s); api.api_key setzen oder Bind-Adresse auf localhost beschränken", addr)
	}
	go func(srv *http.Server) {
		var err error
		if tlsConfig != nil {
			// Das Zertifikat wurde bereits oben geladen und validiert;
			// ServeTLS verwendet es aus TLSConfig und richtet HTTP/2 ein.
			err = srv.ServeTLS(ln, "", "")
		} else {
			err = srv.Serve(ln)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Logf(host.LevelError, "HTTP-API beendet: %v", err)
		}
	}(srv)
	return nil
}

// Stop fährt den Server kontrolliert herunter.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	srv := s.srv
	started := s.started
	s.started = false
	s.srv = nil
	s.ln = nil
	s.mu.Unlock()
	if !started || srv == nil {
		return nil
	}
	err := srv.Shutdown(ctx)
	if err != nil {
		// Nach Ablauf des Timeouts offene Verbindungen hart schließen,
		// damit der Dienst nicht an laufenden Anfragen hängen bleibt.
		_ = srv.Close()
	}
	return err
}

// Started meldet, ob der Server läuft.
func (s *Server) Started() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.started
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			s.log.Logf(host.LevelError, "API-Panic bei %s %s: %v", r.Method, r.URL.Path, rec)
			http.Error(w, "interner Fehler", http.StatusInternalServerError)
		}
	}()
	if s.cfg.AccessCheck != nil {
		ip := clientIP(r.RemoteAddr)
		if !s.cfg.AccessCheck(ip) {
			s.log.Logf(host.LevelDebug, "API-Zugriff von %s durch OnAccess abgelehnt", ip)
			http.Error(w, "Zugriff nicht erlaubt", http.StatusForbidden)
			return
		}
	}
	if !s.methodAllowed(r.Method) {
		w.Header().Set("Allow", s.allowHeader())
		http.Error(w, "Methode nicht erlaubt", http.StatusMethodNotAllowed)
		return
	}

	route, params, ok := s.lookup(r.Method, r.URL.Path)
	// HEAD verwendet dieselbe Route wie GET, wenn keine eigene HEAD-Route
	// registriert ist. Go unterdrückt den Antwortkörper automatisch.
	if r.Method == http.MethodHead && (!ok || route.Method == "*") {
		if getRoute, getParams, getOK := s.lookup(http.MethodGet, r.URL.Path); getOK {
			route, params, ok = getRoute, getParams, true
		}
	}
	// OPTIONS beantwortet die Frage nach den unterstützten Methoden, sofern
	// keine ausdrückliche OPTIONS-Route registriert ist.
	if r.Method == http.MethodOptions && (!ok || route.Method == "*") {
		w.Header().Set("Allow", s.allowHeader())
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	// API- und Kalenderfunktionen sind unabhängig voneinander aktivierbar.
	// Nicht aktivierte Routen bleiben unsichtbar (404), auch wenn das
	// Routenregister sie für eine spätere Aktivierung vorhält.
	if !s.routeEnabled(route) {
		http.NotFound(w, r)
		return
	}
	// Die Timer-Kalenderroute ist ausdrücklich von der API-Authentifizierung
	// und von api.permissions.read getrennt. Sie ist ausschließlich lesend,
	// nutzt die gemeinsame Transportprüfung (Bind/OnAccess) und liefert
	// statische, eingebettete Ressourcen mit eigenen Sicherheitsheadern aus.
	if route.kind != routeTimer {
		if !s.authorized(r, route) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="vbxd"`)
			http.Error(w, "nicht autorisiert", http.StatusUnauthorized)
			return
		}
		if isReadMethod(r.Method) && !s.readAllowed() {
			s.log.Logf(host.LevelDebug, "API-Zugriff verweigert: Leseberechtigung fehlt (api.permissions.read)")
			http.Error(w, "Leseberechtigung fehlt", http.StatusForbidden)
			return
		}
	}
	switch route.kind {
	case routeHealth:
		s.serveHealth(w, r)
		return
	case routeExplorer:
		s.serveExplorer(w, r)
		return
	case routeTimer:
		s.serveTimer(w, r)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, int64(s.cfg.MaxBodyBytes)+1))
	if err != nil {
		http.Error(w, "Anfrage konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	if len(body) > s.cfg.MaxBodyBytes {
		http.Error(w, "Anfrage zu groß", http.StatusRequestEntityTooLarge)
		return
	}
	headers := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		headers[k] = strings.Join(vals, ", ")
	}
	req := host.APIRequest{
		Method:     r.Method,
		Path:       r.URL.Path,
		Query:      r.URL.RawQuery,
		RemoteAddr: r.RemoteAddr,
		Headers:    headers,
		Body:       string(body),
		Params:     params,
	}
	resp := s.handler(req, route.Handler)
	if resp.Status == 0 {
		resp.Status = http.StatusOK
	}
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(resp.Status)
	_, _ = io.WriteString(w, resp.Body)
	s.log.Logf(host.LevelDebug, "API %s %s -> %d (%s)", r.Method, r.URL.Path, resp.Status, route.Handler)
}

// healthResponse ist das JSON-Schema des internen Standard-Healthchecks.
// status kennt ausschließlich ok und notok.
type healthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
	Started string `json:"started"`
	Uptime  string `json:"uptime"`
	Reason  string `json:"reason,omitempty"`
}

// serveHealth beantwortet den internen Standard-Healthcheck. Die Route wurde
// bereits durch die normalen API-Prüfungen (OnAccess, Methode, Authentifizierung,
// Leseberechtigung) geführt.
func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	httpStatus := http.StatusOK
	reason := ""
	if s.cfg.HealthCheck != nil {
		if ok, why := s.cfg.HealthCheck(); !ok {
			status = "notok"
			httpStatus = http.StatusServiceUnavailable
			reason = why
		}
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	started := s.cfg.StartedAt
	uptime := now.Sub(started)
	if uptime < 0 {
		uptime = 0
	}
	payload := healthResponse{
		Status:  status,
		Service: s.cfg.ServiceName,
		Started: started.UTC().Format(time.RFC3339),
		Uptime:  formatHealthUptime(uptime),
		Reason:  reason,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "Healthcheck konnte nicht erstellt werden", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(httpStatus)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// formatHealthUptime formatiert die Laufzeit für den Healthcheck, z. B.
// "1h 0m", "5m 3s" oder "12s".
func formatHealthUptime(d time.Duration) string {
	total := int64(d / time.Second)
	hours := total / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60
	switch {
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// apiActive meldet, ob die API-Routen aktuell freigegeben sind. Ohne
// ausdrückliche Funktion gilt die API als aktiv, damit ein direkt erzeugter
// Server in Tests wie bisher verwendbar bleibt.
func (s *Server) apiActive() bool {
	return s.cfg.APIActive == nil || s.cfg.APIActive()
}

// routeEnabled steuert die Sichtbarkeit einer Route anhand der unabhängig
// aktivierbaren Funktionen Kalender und API.
func (s *Server) routeEnabled(route Route) bool {
	switch route.kind {
	case routeTimer:
		return s.cfg.CalendarEnabled
	case routeHealth, routeExplorer, routeVBB:
		return s.apiActive()
	default:
		return false
	}
}

func (s *Server) methodAllowed(method string) bool {
	_, ok := s.allowedMethods[strings.ToUpper(strings.TrimSpace(method))]
	return ok
}

// allowHeader liefert die Liste der erlaubten Methoden für 405- und
// OPTIONS-Antworten.
func (s *Server) allowHeader() string {
	return strings.Join(s.cfg.AllowedMethods, ", ")
}

// authorized prüft die Authentifizierung nach Methode und Route.
//
// Ist die globale Authentifizierung aktiviert, verlangen schreibende Methoden
// immer einen gültigen Token. GET, HEAD und OPTIONS sind standardmäßig anonym,
// können aber pro Route über requireAuth geschützt werden. Ist die
// Authentifizierung deaktiviert, bleiben die Routen anonym; ein trotzdem
// mitgesendeter Token muss in jedem Fall gültig sein und wird niemals als
// anonyme Anfrage behandelt.
func (s *Server) authorized(r *http.Request, route Route) bool {
	token := requestToken(r)
	if !s.cfg.AuthEnabled {
		if token == "" {
			return true
		}
		return s.cfg.APIKey != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.APIKey)) == 1
	}
	if s.cfg.APIKey == "" {
		// Authentifizierung ist aktiviert, aber kein Schlüssel verfügbar:
		// Zugriffe werden abgelehnt, statt ungeschützt durchzulaufen.
		return false
	}
	if token != "" {
		return subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.APIKey)) == 1
	}
	if route.RequireAuth {
		return false
	}
	switch strings.ToUpper(r.Method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// readAllowed liefert die Leseberechtigung; ohne ausdrückliche Angabe ist
// Lesen erlaubt.
func (s *Server) readAllowed() bool {
	return s.cfg.ReadAllowed == nil || *s.cfg.ReadAllowed
}

// isReadMethod meldet, ob eine Methode ausschließlich lesend ist.
func isReadMethod(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

// requestToken liest den Bearer-Token oder den älteren X-API-Key-Header.
func requestToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if token := strings.TrimSpace(auth[len("Bearer "):]); token != "" {
			return token
		}
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

// clientIP entfernt den Port aus RemoteAddr und normalisiert die Adresse.
// IPv4-in-IPv6-Adressen werden auf ihre IPv4-Form abgebildet.
func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(host, "[]")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// lookup sucht die passende Route. Bei mehreren Treffern gewinnt die
// spezifischste Route: feste Segmente vor {param} vor "*". Dadurch kann ein
// allgemeiner Zweig wie /api/* einen exakten Pfad /api/status nicht
// überschreiben, unabhängig von der Registrierungsreihenfolge.
func (s *Server) lookup(method, path string) (Route, map[string]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best Route
	var bestParams map[string]string
	bestScore := -1
	for _, rt := range s.routes {
		if rt.Method != "*" && !strings.EqualFold(rt.Method, method) {
			continue
		}
		params, ok := matchPath(rt.Path, path)
		if !ok {
			continue
		}
		score := routeScore(rt.Path)
		if rt.Method != "*" {
			// Eine Route für die konkrete Methode geht der Platzhalter-
			// methode vor.
			score += 1000
		}
		if score > bestScore {
			best, bestParams, bestScore = rt, params, score
		}
	}
	if bestScore < 0 {
		return Route{}, nil, false
	}
	return best, bestParams, true
}

// routeScore bewertet die Spezifität eines Pfads.
func routeScore(pattern string) int {
	score := 0
	for _, seg := range splitPath(pattern) {
		switch {
		case seg == "*":
			// zählt nicht
		case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
			score += 1
		default:
			score += 2
		}
	}
	return score
}

// matchPath vergleicht ein Muster mit einem Pfad. Segmente der Form {name}
// werden als Parameter übernommen; ein letztes Segment "*" passt auf den Rest.
func matchPath(pattern, path string) (map[string]string, bool) {
	pp := splitPath(pattern)
	sp := splitPath(path)
	params := make(map[string]string)
	for i := 0; i < len(pp); i++ {
		if pp[i] == "*" && i == len(pp)-1 {
			if len(sp) > i {
				params["*"] = strings.Join(sp[i:], "/")
			}
			return params, true
		}
		if i >= len(sp) {
			return nil, false
		}
		if strings.HasPrefix(pp[i], "{") && strings.HasSuffix(pp[i], "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(pp[i], "{"), "}")
			if name == "" {
				return nil, false
			}
			params[name] = sp[i]
			continue
		}
		if pp[i] != sp[i] {
			return nil, false
		}
	}
	return params, len(pp) == len(sp)
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// isTimerPath meldet, ob der Pfad den reservierten Timer-Kalenderpfad
// bezeichnet, unabhängig von überzähligen Schrägstrichen am Rand.
func isTimerPath(path string) bool {
	segments := splitPath(path)
	return len(segments) == 1 && segments[0] == "timer"
}
