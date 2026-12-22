package vbxd

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"vbx-core/host"
	"vbxd/logging"
	"vbxd/timercalendar"
)

// ErrAPIUnavailable meldet, dass keine HTTP-API-Implementierung installiert
// ist.
var ErrAPIUnavailable = errors.New("HTTP-API ist in dieser VBXD-Runtime nicht verfügbar")

// APIServerConfig ist die hostneutrale Konfiguration des HTTP-Servers. Sie
// enthält ausschließlich Typen aus dem Kern und aus host, damit der Kern keine
// konkrete Serverimplementierung importieren muss.
type APIServerConfig struct {
	Bind           string
	APIKey         string
	AuthEnabled    bool
	TLSCert        string
	TLSKey         string
	AllowedMethods []string
	MaxBodyBytes   int
	// AccessCheck ist die optionale IP-Zugriffskontrolle. nil bedeutet:
	// keine zusätzliche Einschränkung.
	AccessCheck func(ip string) bool
	// ReadAllowed steuert, ob GET- und HEAD-Anfragen ausgeführt werden
	// dürfen.
	ReadAllowed bool
	// ServiceName ist der Name des installierten Dienstes für den internen
	// Standard-Healthcheck.
	ServiceName string
	// StartedAt ist der Startzeitpunkt des Dienstes.
	StartedAt time.Time
	// HealthCheck liefert den Betriebszustand des Dienstes. nil bedeutet
	// betriebsbereit.
	HealthCheck func() (ok bool, reason string)
	// TimerCalendar liefert eine lesende Momentaufnahme der registrierten
	// Timer dieses Dienstes für die Kalenderansicht unter /timer. nil bedeutet:
	// keine Timer. Die Funktion darf Timer weder starten noch verändern.
	TimerCalendar func() []timercalendar.Timer
	// CalendarEnabled aktiviert die Timer-Kalenderroute /timer unabhängig von
	// der programmatischen API.
	CalendarEnabled bool
	// APIActive meldet, ob die API-Routen (einschließlich /health und API
	// Explorer) aktuell freigegeben sind. nil bedeutet: aktiv (direkte
	// Serververwendung in Tests).
	APIActive func() bool
	// Handler führt die zu einer Route gehörende VBX-Prozedur aus.
	Handler func(host.APIRequest, string) host.APIResponse
}

// APIServer ist die vom Kern benötigte HTTP-Server-Schnittstelle.
type APIServer interface {
	Start() error
	Stop(ctx context.Context) error
	Started() bool
	Route(method, path, handler string, requireAuth bool) error
}

// APIFactory erzeugt einen HTTP-Server. Die Implementierung wird von VBXD
// beim Prozessstart installiert (siehe Paket vbxd/apibridge).
type APIFactory func(APIServerConfig, *logging.Logger) APIServer

// apiFactoryHolder vermeidet die Speicherung eines nil-Interface in
// atomic.Value. Die Installation erfolgt einmalig beim Prozessstart, bevor
// eine Runtime erzeugt wird.
type apiFactoryHolder struct{ f APIFactory }

var apiFactory atomic.Value

// SetAPIFactory installiert die HTTP-API-Implementierung. nil entfernt sie.
func SetAPIFactory(f APIFactory) {
	apiFactory.Store(apiFactoryHolder{f: f})
}

func getAPIFactory() APIFactory {
	h, _ := apiFactory.Load().(apiFactoryHolder)
	return h.f
}

// APIAvailable meldet, ob eine HTTP-API-Implementierung installiert ist.
func APIAvailable() bool {
	return getAPIFactory() != nil
}
