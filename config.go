package vbxd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"vbx-core/vbbsign"
	"vbxd/logging"
)

// Config ist die Dienstkonfiguration von VBXD. Sie wird als JSON neben der
// Programminformation abgelegt; die .vbb-Datei selbst bleibt unverändert.
type Config struct {
	Name            string         `json:"name"`
	DisplayName     string         `json:"display_name,omitempty"`
	Description     string         `json:"description,omitempty"`
	Program         string         `json:"program"`
	WorkingDir      string         `json:"working_dir,omitempty"`
	ShutdownTimeout int            `json:"shutdown_timeout"` // Millisekunden
	Log             LogConfig      `json:"log"`
	HTTP            HTTPConfig     `json:"http"`
	Calendar        CalendarConfig `json:"calendar"`
	API             APIConfig      `json:"api"`
	Service         ServiceConfig  `json:"service,omitempty"`
	Timers          TimerConfig    `json:"timers"`
	Signing         SigningConfig  `json:"signing"`

	// SystemServices steuert, welche externen Betriebssystemdienste eine VBB
	// starten, stoppen oder neu starten darf. Fehlt der Block, ist die
	// Dienststeuerung vollständig gesperrt. Die Freigaben stammen
	// ausschließlich aus dieser Datei; die VBB kann sie nicht erweitern.
	SystemServices *SystemServicesConfig `json:"system_services,omitempty"`

	// BaseDir ist das Verzeichnis der geladenen JSON-Datei. Es dient zum
	// Auflösen relativer Pfade, insbesondere der Übergabedatei für die
	// API-Schlüsselinitialisierung, und wird nicht serialisiert.
	BaseDir string `json:"-"`

	// resolvedAPIKey enthält den zur Laufzeit ermittelten Schlüssel. Er wird
	// bewusst nicht in die JSON-Datei zurückgeschrieben.
	resolvedAPIKey string
}

// LogConfig konfiguriert die Protokollierung. Reguläre Meldungen gehen
// ausschließlich in die Logdatei; Konsole und Windows-Ereignisprotokoll sind
// nicht konfigurierbar. Rotation ist optional und nutzt entweder die
// Größenrotation (type "size") oder die Tagesrotation (type "daily").
type LogConfig struct {
	Level    string           `json:"level"`
	File     string           `json:"file,omitempty"`
	Rotation logging.Rotation `json:"rotation,omitempty"`
}

// HTTPConfig konfiguriert den gemeinsamen HTTP-Listener für API und
// Timer-Kalender. Es gibt genau einen Listener je Runtime; er wird nur
// gestartet, wenn mindestens eine HTTP-Funktion aktiviert ist.
type HTTPConfig struct {
	Bind string `json:"bind"`
}

// CalendarConfig konfiguriert den Timer-Kalender. Der Kalender ist unabhängig
// von der programmatischen API aktivierbar und benötigt keinen Aufruf von
// api.Start().
type CalendarConfig struct {
	Enabled bool `json:"enabled"`
}

// APIConfig konfiguriert die programmatische HTTP-API.
type APIConfig struct {
	Enabled bool `json:"enabled"`
	// Bind ist der frühere Ort der Bind-Adresse. Neue Konfigurationen setzen
	// http.bind; ein vorhandenes api.bind wird beim Laden weiterhin
	// übernommen, sofern http.bind nicht ausdrücklich angegeben ist.
	Bind           string         `json:"bind,omitempty"`
	APIKey         string         `json:"api_key,omitempty"` // ältere, direkte Schlüsselangabe
	TLSCert        string         `json:"tls_cert,omitempty"`
	TLSKey         string         `json:"tls_key,omitempty"`
	AllowedMethods []string       `json:"allowed_methods,omitempty"`
	MaxBodyBytes   int            `json:"max_body_bytes,omitempty"`
	Authentication AuthConfig     `json:"authentication"`
	Permissions    APIPermissions `json:"permissions"`
}

// APIPermissions steuert, welche Aktionen über die HTTP-API und über
// sicherheitsrelevante Runtime-Funktionen ausgeführt werden dürfen. Die Werte
// stammen ausschließlich aus der Dienstkonfiguration; eine VBB kann sie nicht
// erweitern. Nicht ausdrücklich freigegebene Aktionen sind verboten.
type APIPermissions struct {
	// Read erlaubt GET- und HEAD-Anfragen. Der Standard ist true, damit
	// bestehende lesende Routen unverändert funktionieren.
	Read bool `json:"read"`

	Services ServiceControlPermissions `json:"services"`
}

// ServiceControlPermissions ist die frühere Konfiguration der Dienststeuerung
// (api.permissions.services). Sie wird nur noch eingelesen, um eine
// bestehende Freigabe nicht stillschweigend zu ignorieren: Enthält sie
// Einträge, verweigert VBXD den Start mit einem Hinweis auf
// system_services.allowed. Die Nullwerte (enabled false, leere Listen) sind
// zulässig und bedeuten "keine Dienststeuerung".
type ServiceControlPermissions struct {
	Enabled bool     `json:"enabled"`
	Start   []string `json:"start,omitempty"`
	Stop    []string `json:"stop,omitempty"`
	Restart []string `json:"restart,omitempty"`
}

// SystemServicesConfig ist die verbindliche Freigabeliste für externe
// Betriebssystemdienste. Der Schlüssel von Allowed ist der Dienstname des
// Betriebssystems (Windows-Dienstname bzw. systemd-Unit), der Wert nennt die
// erlaubten Aktionen start, stop und restart. Eine fehlende Liste
// (allowed fehlt) ist ein Konfigurationsfehler; eine leere Liste erlaubt
// nichts. restart muss ausdrücklich genannt werden.
type SystemServicesConfig struct {
	Allowed map[string][]string `json:"allowed"`
}

// AllowedActions liefert die freigegebenen Aktionen eines Dienstes. Die Suche
// ignoriert Groß-/Kleinschreibung und umgebende Leerzeichen des Dienstnamens.
// Ein nicht aufgeführter Dienst liefert false.
func (s *SystemServicesConfig) AllowedActions(name string) ([]string, bool) {
	if s == nil || s.Allowed == nil {
		return nil, false
	}
	name = strings.TrimSpace(name)
	for entry, actions := range s.Allowed {
		if strings.EqualFold(strings.TrimSpace(entry), name) {
			return actions, true
		}
	}
	return nil, false
}

// AuthConfig konfiguriert die API-Authentifizierung.
type AuthConfig struct {
	Enabled bool   `json:"enabled,omitempty"`
	Type    string `json:"type,omitempty"`
	Sec     bool   `json:"sec,omitempty"`
	// Key ist bei sec=false ein Dateipfad und bei sec=true ein
	// Registry-Pfad (z. B. HKCU\Software\VBX\Services\Demo\ApiKey).
	Key string `json:"api_key,omitempty"`
	// HandoverFile ist die geschützte Klartextdatei für die einmalige
	// Schlüsselinitialisierung. Leer = api-key.txt im Konfigurationsordner.
	HandoverFile string `json:"handover_file,omitempty"`
}

// ServiceConfig konfiguriert das Dienststartverhalten.
type ServiceConfig struct {
	StartType string `json:"start_type,omitempty"`
	Account   string `json:"account,omitempty"`
}

// TimerConfig konfiguriert die Ereignisausführung.
type TimerConfig struct {
	// MaxConcurrent begrenzt die Zahl gleichzeitig aktiver Timer-Rückrufe.
	// Ein Rückruf belegt einen Platz, bis er zurückkehrt, auch während eines
	// blockierenden Builtins. Bei Erreichen des Limits wartet der nächste
	// Timer, bis ein Platz frei wird.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
}

// SigningConfig benennt die Herausgeber, deren Signatur VBXD akzeptiert.
//
// Die Einträge verweisen auf vorhandene öffentliche Schlüssel im Format von
// id_sig.pub (Datei oder Ordner mit id_sig.pub). Fehlt das Feld ganz, sucht
// VBXD den Schlüssel ausschließlich in VBX_SIGN_DIR oder im Verzeichnis der
// VBXD-EXE (vbbsign.LocatePublicKey). Es gibt bewusst keinen Schalter zum
// Abschalten der Prüfung: Eine ausdrücklich leere Liste ist ein Fehler und
// ohne gültigen Herausgeberschlüssel startet VBXD nicht.
type SigningConfig struct {
	TrustedKeys []string `json:"trusted_keys"`
}

// TrustedKeySource beschreibt die Vertrauensanker samt Herkunft. Origin und Dir
// dienen ausschließlich der Fehlermeldung, damit ein fehlender Schlüssel mit
// Quelle und Verzeichnis nachvollziehbar ist.
type TrustedKeySource struct {
	Entries []string
	Origin  string
	Dir     string
}

// TrustedKeySource liefert die Vertrauensanker und ihre Herkunft. Ohne
// signing.trusted_keys (Feld fehlt) gelten ausschließlich VBX_SIGN_DIR oder das
// Verzeichnis der VBXD-EXE. Eine ausdrücklich leere Liste bleibt ein Fehler,
// damit sich die Prüfung nicht über die Konfiguration abschalten lässt.
func (c *Config) TrustedKeySource() (TrustedKeySource, error) {
	if c == nil {
		return TrustedKeySource{}, errors.New("Konfiguration fehlt")
	}
	if c.Signing.TrustedKeys == nil {
		loc, err := vbbsign.LocatePublicKey()
		if err != nil {
			return TrustedKeySource{}, err
		}
		return TrustedKeySource{Entries: []string{loc.Dir}, Origin: loc.Source, Dir: loc.Dir}, nil
	}
	if len(c.Signing.TrustedKeys) == 0 {
		return TrustedKeySource{}, errors.New("signing.trusted_keys ist leer: VBXD führt nur signierte Programme vertrauenswürdiger Herausgeber aus")
	}
	return TrustedKeySource{Entries: c.Signing.TrustedKeys, Origin: "signing.trusted_keys"}, nil
}

// TrustedKeyEntries liefert nur die Pfade der Vertrauensanker.
func (c *Config) TrustedKeyEntries() ([]string, error) {
	src, err := c.TrustedKeySource()
	if err != nil {
		return nil, err
	}
	return src.Entries, nil
}

// defaultHTTPBind ist die Standard-Bind-Adresse des gemeinsamen HTTP-Listeners.
// Sie ist absichtlich auf localhost beschränkt, damit weder API noch
// Timer-Kalender ungeschützt im Netz erreichbar sind.
const defaultHTTPBind = "127.0.0.1:49180"

// DefaultConfig liefert die Standardwerte. Die Bind-Adresse ist absichtlich
// auf localhost beschränkt.
func DefaultConfig() Config {
	return Config{
		ShutdownTimeout: 30000,
		Service:         ServiceConfig{StartType: "automatic", Account: "LocalSystem"},
		Log: LogConfig{
			Level: "info",
		},
		HTTP: HTTPConfig{
			Bind: defaultHTTPBind,
		},
		Calendar: CalendarConfig{
			Enabled: false,
		},
		API: APIConfig{
			Enabled:        false,
			AllowedMethods: []string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"},
			MaxBodyBytes:   1 << 20,
			// Lesen bleibt standardmäßig erlaubt; die Dienststeuerung ist
			// bewusst gesperrt, bis sie ausdrücklich freigegeben wird.
			Permissions: APIPermissions{Read: true},
		},
		Timers: TimerConfig{MaxConcurrent: 4},
	}
}

// EffectiveHTTPBind liefert die tatsächlich verwendete Bind-Adresse des
// gemeinsamen HTTP-Listeners. Neue Konfigurationen verwenden http.bind; zur
// Rückwärtskompatibilität wird ein gesetztes api.bind übernommen, solange
// http.bind nicht ausdrücklich abweicht.
func (c *Config) EffectiveHTTPBind() string {
	if c == nil {
		return defaultHTTPBind
	}
	httpBind := strings.TrimSpace(c.HTTP.Bind)
	legacyBind := strings.TrimSpace(c.API.Bind)
	if httpBind != "" && httpBind != defaultHTTPBind {
		return httpBind
	}
	if legacyBind != "" {
		return legacyBind
	}
	if httpBind != "" {
		return httpBind
	}
	return defaultHTTPBind
}

// decodeConfig liest und normalisiert eine Konfigurationsdatei, ohne die
// inhaltlichen Regeln zu prüfen. Der Dienststart nutzt diesen Schritt, um
// Logging und Logpfade früh zu ermitteln; die vollständige Prüfung erfolgt
// anschließend über Validate.
func decodeConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Erkennen, ob http.bind ausdrücklich gesetzt wurde. Nur wenn das nicht
	// der Fall ist, wird ein älteres api.bind als gemeinsame Bind-Adresse
	// übernommen.
	var presence struct {
		HTTP *struct {
			Bind *string `json:"bind"`
		} `json:"http"`
		API *struct {
			Bind *string `json:"bind"`
		} `json:"api"`
	}
	_ = json.Unmarshal(data, &presence)
	cfg := DefaultConfig()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("Konfiguration %s: %w", path, err)
	}
	// http.bind hat Vorrang. Ist es ausdrücklich gesetzt, wird ein älteres
	// api.bind verworfen; fehlt es, wird ein vorhandenes api.bind als
	// gemeinsame Bind-Adresse übernommen.
	httpBindExplicit := presence.HTTP != nil && presence.HTTP.Bind != nil &&
		strings.TrimSpace(*presence.HTTP.Bind) != ""
	if httpBindExplicit {
		cfg.API.Bind = ""
	} else if legacy := strings.TrimSpace(cfg.API.Bind); legacy != "" {
		cfg.HTTP.Bind = legacy
		cfg.API.Bind = ""
	}
	cfg.applyDefaults()
	baseDir := filepath.Dir(path)
	if abs, err := filepath.Abs(baseDir); err == nil {
		baseDir = abs
	}
	cfg.BaseDir = baseDir
	cfg.resolvePaths(baseDir)
	return &cfg, nil
}

// LoadConfig liest eine Konfigurationsdatei und ergänzt fehlende Werte mit
// den Standardwerten.
func LoadConfig(path string) (*Config, error) {
	cfg, err := decodeConfig(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("Konfiguration %s: %w", path, err)
	}
	return cfg, nil
}

// Save schreibt die Konfiguration im JSON-Format.
func (c *Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) applyDefaults() {
	def := DefaultConfig()
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = def.ShutdownTimeout
	}
	if strings.TrimSpace(c.Log.Level) == "" {
		c.Log.Level = def.Log.Level
	}
	if strings.TrimSpace(c.HTTP.Bind) == "" {
		c.HTTP.Bind = def.HTTP.Bind
	}
	if c.API.Authentication.Enabled && strings.TrimSpace(c.API.Authentication.Type) == "" {
		c.API.Authentication.Type = "bearer"
	}
	if len(c.API.AllowedMethods) == 0 {
		c.API.AllowedMethods = def.API.AllowedMethods
	}
	if c.API.MaxBodyBytes <= 0 {
		c.API.MaxBodyBytes = def.API.MaxBodyBytes
	}
	if c.Timers.MaxConcurrent <= 0 {
		c.Timers.MaxConcurrent = def.Timers.MaxConcurrent
	}
	if c.DisplayName == "" {
		c.DisplayName = c.Name
	}
	if strings.TrimSpace(c.Service.StartType) == "" {
		c.Service.StartType = def.Service.StartType
	}
	if strings.TrimSpace(c.Service.Account) == "" {
		c.Service.Account = def.Service.Account
	}
}

// resolvePaths macht relative Programmpfade relativ zur Konfigurationsdatei
// absolut. So bleibt eine Installation unabhängig vom Arbeitsverzeichnis des
// Dienstes.
func (c *Config) resolvePaths(baseDir string) {
	resolve := func(p string) string {
		if strings.TrimSpace(p) == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Clean(filepath.Join(baseDir, p))
	}
	c.Program = resolve(c.Program)
	c.WorkingDir = resolve(c.WorkingDir)
	c.Log.File = resolve(c.Log.File)
	c.API.TLSCert = resolve(c.API.TLSCert)
	c.API.TLSKey = resolve(c.API.TLSKey)
	if !c.API.Authentication.Sec {
		c.API.Authentication.Key = resolve(c.API.Authentication.Key)
	}
	c.API.Authentication.HandoverFile = resolve(c.API.Authentication.HandoverFile)
	for i, entry := range c.Signing.TrustedKeys {
		c.Signing.TrustedKeys[i] = resolve(entry)
	}
}

// HandoverPath liefert die Übergabedatei für die einmalige
// API-Schlüsselinitialisierung. Ohne ausdrückliche Angabe wird api-key.txt im
// Verzeichnis der Konfigurationsdatei verwendet.
func (c *Config) HandoverPath() string {
	if p := strings.TrimSpace(c.API.Authentication.HandoverFile); p != "" {
		if filepath.IsAbs(p) || strings.TrimSpace(c.BaseDir) == "" {
			return p
		}
		return filepath.Join(c.BaseDir, p)
	}
	if strings.TrimSpace(c.BaseDir) == "" {
		return ""
	}
	return filepath.Join(c.BaseDir, "api-key.txt")
}

// EffectiveAPIKey liefert den zur Laufzeit ermittelten oder den direkt in der
// Konfiguration angegebenen API-Schlüssel.
func (c *Config) EffectiveAPIKey() string {
	if c == nil {
		return ""
	}
	if c.resolvedAPIKey != "" {
		return c.resolvedAPIKey
	}
	return c.API.APIKey
}

// Validate prüft die Konfiguration vor dem Start.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Program) == "" {
		return errors.New("program fehlt")
	}
	if c.ShutdownTimeout <= 0 {
		return errors.New("shutdown_timeout muss größer als 0 sein")
	}
	if c.Log.Level != "" {
		switch strings.ToLower(c.Log.Level) {
		case "debug", "info", "warning", "warn", "error", "critical", "fatal":
		default:
			return fmt.Errorf("unbekannter Log-Level %q", c.Log.Level)
		}
	}
	if err := c.Log.Rotation.Validate(); err != nil {
		return fmt.Errorf("log.rotation: %w", err)
	}
	if bind := strings.TrimSpace(c.EffectiveHTTPBind()); bind != "" {
		hostPart, _, err := net.SplitHostPort(bind)
		if err != nil {
			return fmt.Errorf("http.bind %q ist keine gültige Adresse host:port: %w", bind, err)
		}
		loopback := isLoopbackHost(hostPart)
		if c.Calendar.Enabled && !loopback {
			return errors.New("http.bind: der Timer-Kalender ist ausschließlich an Loopback-Adressen freigegeben; für Netzwerkzugriff ist ein vorgeschalteter zugriffsgeschützter Proxy zu verwenden")
		}
		if c.API.Enabled && !c.API.Authentication.Enabled && strings.TrimSpace(c.API.APIKey) == "" && !loopback {
			return errors.New("http.bind: eine erreichbare HTTP-API benötigt Authentifizierung; api.authentication.enabled aktivieren oder ausschließlich an localhost binden")
		}
	}
	for _, m := range c.API.AllowedMethods {
		switch strings.ToUpper(strings.TrimSpace(m)) {
		case "GET", "POST", "PUT", "DELETE", "HEAD", "OPTIONS", "PATCH":
		default:
			return fmt.Errorf("api.allowed_methods: unbekannte Methode %q", m)
		}
	}
	if legacy := c.API.Permissions.Services; legacy.Enabled || len(legacy.Start)+len(legacy.Stop)+len(legacy.Restart) > 0 {
		return errors.New("api.permissions.services wird nicht mehr unterstützt: Dienststeuerung ausschließlich über system_services.allowed freigeben")
	}
	if c.SystemServices != nil {
		if c.SystemServices.Allowed == nil {
			return errors.New("system_services.allowed fehlt: Ohne ausdrückliche Freigabeliste ist keine Dienststeuerung möglich")
		}
		seen := make(map[string]string, len(c.SystemServices.Allowed))
		for service, actions := range c.SystemServices.Allowed {
			name := strings.TrimSpace(service)
			if name == "" {
				return errors.New("system_services.allowed: leerer Dienstname")
			}
			if strings.ContainsAny(name, "\r\n") {
				return fmt.Errorf("system_services.allowed: Dienstname %q darf keine Zeilenumbrüche enthalten", name)
			}
			key := strings.ToLower(name)
			if first, ok := seen[key]; ok {
				return fmt.Errorf("system_services.allowed: Dienst %q ist mehrfach aufgeführt (auch als %q); Groß-/Kleinschreibung wird nicht unterschieden", name, first)
			}
			seen[key] = name
			for _, action := range actions {
				switch strings.ToLower(strings.TrimSpace(action)) {
				case "start", "stop", "restart":
				default:
					return fmt.Errorf("system_services.allowed[%q]: unbekannte Aktion %q (erlaubt: start, stop, restart)", name, action)
				}
			}
		}
	}
	if (c.API.TLSCert == "") != (c.API.TLSKey == "") {
		return errors.New("api.tls_cert und api.tls_key müssen gemeinsam gesetzt werden")
	}
	if c.API.TLSCert != "" {
		if _, err := os.Stat(c.API.TLSCert); err != nil {
			return fmt.Errorf("api.tls_cert: %w", err)
		}
		if _, err := os.Stat(c.API.TLSKey); err != nil {
			return fmt.Errorf("api.tls_key: %w", err)
		}
	}
	if c.Service.Account != "" {
		if strings.ContainsAny(c.Service.Account, "\r\n") {
			return errors.New("service.account darf keine Zeilenumbrüche enthalten")
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.Service.StartType)) {
	case "auto", "automatic", "manual", "disabled", "delayed", "delayed-auto":
	default:
		return fmt.Errorf("unbekannter service.start_type %q", c.Service.StartType)
	}
	if c.API.Enabled && c.API.Authentication.Enabled {
		authType := strings.ToUpper(strings.TrimSpace(c.API.Authentication.Type))
		if authType != "" && authType != "BEARER" {
			return fmt.Errorf("api.authentication.type: nicht unterstütztes Verfahren %q (erwartet: bearer)", c.API.Authentication.Type)
		}
		if strings.TrimSpace(c.API.Authentication.Key) == "" {
			return errors.New("api.authentication.api_key fehlt")
		}
		if !c.API.Authentication.Sec {
			if _, err := os.Stat(c.API.Authentication.Key); err != nil {
				return fmt.Errorf("api.authentication.api_key: %w", err)
			}
		}
	}
	src, err := c.TrustedKeySource()
	if err != nil {
		return err
	}
	if _, err := vbbsign.LoadTrustedPublishers(src.Entries); err != nil {
		if c.Signing.TrustedKeys == nil {
			return fmt.Errorf("öffentlicher Signaturschlüssel fehlt oder ist ungültig\nQuelle: %s\nVerzeichnis: %s\nErwartete Datei: %s\nUrsache: %w",
				src.Origin, src.Dir, vbbsign.PublicKeyName, err)
		}
		return fmt.Errorf("signing.trusted_keys: %w", err)
	}
	return nil
}

// isLoopbackHost meldet, ob der Host-Teil einer Bind-Adresse ausschließlich
// lokale Verbindungen zulässt.
func isLoopbackHost(hostPart string) bool {
	if strings.EqualFold(strings.TrimSpace(hostPart), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(hostPart), "[]"))
	return ip != nil && ip.IsLoopback()
}

// NewLogger erstellt den Logger aus der Konfiguration.
func (c *Config) NewLogger() (*logging.Logger, error) {
	return logging.New(logging.Options{
		Level:    c.Log.Level,
		File:     c.Log.File,
		Service:  c.Name,
		Rotation: c.Log.Rotation,
	})
}

// Home liefert das VBXD-Datenverzeichnis. VBXD_HOME hat Vorrang.
func Home() string {
	if h := strings.TrimSpace(os.Getenv("VBXD_HOME")); h != "" {
		return h
	}
	if os.Getenv("ProgramData") != "" {
		return filepath.Join(os.Getenv("ProgramData"), "vbxd")
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "vbxd")
	}
	return filepath.Join(os.TempDir(), "vbxd")
}

// ConfigPath liefert den Konfigurationspfad eines Dienstnamens.
func ConfigPath(name string) string {
	return filepath.Join(Home(), normalizeName(name)+".json")
}

// normalizeName macht aus einem Programmnamen einen sicheren Dienstnamen.
func normalizeName(name string) string {
	name = strings.TrimSpace(name)
	if ext := filepath.Ext(name); strings.EqualFold(ext, ".vbb") || strings.EqualFold(ext, ".vb") {
		name = strings.TrimSuffix(name, ext)
	}
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "vbxd"
	}
	return out
}

// ServiceName leitet den Dienstnamen aus einem Programmnamen ab.
func ServiceName(program string) string {
	return normalizeName(program)
}
