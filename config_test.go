package vbxd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vbxd/logging"
)

func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "dienst.vbb")
	if err := os.WriteFile(program, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Name = "MeinDienst"
	cfg.DisplayName = "Mein Dienst"
	cfg.Program = program
	cfg.ShutdownTimeout = 12345
	cfg.API.APIKey = "key"
	cfg.Log.Level = "debug"

	path := filepath.Join(dir, "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Name != cfg.Name || loaded.Program != cfg.Program {
		t.Fatalf("geladen: %+v", loaded)
	}
	if loaded.ShutdownTimeout != 12345 {
		t.Fatalf("shutdown_timeout = %d", loaded.ShutdownTimeout)
	}
	if loaded.API.APIKey != "key" {
		t.Fatalf("api_key fehlt")
	}
	if loaded.API.Bind != "127.0.0.1:49180" {
		t.Fatalf("Standard-Bind nicht gesetzt: %q", loaded.API.Bind)
	}
}

func TestConfigDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "p.vbb")
	if err := os.WriteFile(program, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "c.json")
	content := fmt.Sprintf(`{"name":"x","program":"p.vbb",%s}`, signingFragment())
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Program != program {
		t.Fatalf("relativer Pfad nicht aufgelöst: %q", cfg.Program)
	}
	if cfg.ShutdownTimeout != 30000 {
		t.Fatalf("Standard-Timeout: %d", cfg.ShutdownTimeout)
	}
	if cfg.Log.Level != "info" || cfg.Log.Rotation.Type != "" {
		t.Fatalf("Log-Standard: %+v", cfg.Log)
	}

	cfg.API.Bind = "kaputt"
	if err := cfg.Validate(); err == nil {
		t.Fatal("ungültige Bind-Adresse akzeptiert")
	}
	cfg.API.Bind = "127.0.0.1:0"
	cfg.API.TLSCert = "nur-cert"
	if err := cfg.Validate(); err == nil {
		t.Fatal("einseitige TLS-Konfiguration akzeptiert")
	}
}

func TestSpecConfigShape(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "DemoDienst.vbb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "vbxd.json")
	content := `{
  "name": "DemoDienst",
  "display_name": "VBXD Demo-Dienst",
  "description": "Beispieldienst mit Timer und HTTP-API",
  "program": "DemoDienst.vbb",
  "shutdown_timeout": 10000,
  "service": {"start_type": "automatic", "account": "LocalSystem"},
  "log": {
    "level": "info",
    "file": "logs/DemoDienst.log",
    "rotation": {
      "type": "size",
      "max_file_size": 10485760,
      "max_files": 10
    }
  },
  "api": {
    "enabled": true,
    "bind": "127.0.0.1:49180",
    "authentication": {
      "enabled": true,
      "type": "bearer",
      "sec": true,
      "api_key": "HKCU\\Software\\VBX\\Services\\DemoDienst\\ApiKey"
    }
  }
}`
	content = strings.Replace(content, "{", "{"+signingFragment()+",", 1)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Service.StartType != "automatic" || cfg.Service.Account != "LocalSystem" {
		t.Fatalf("service: %+v", cfg.Service)
	}
	if cfg.Log.Rotation.Type != "size" || cfg.Log.Rotation.MaxFileSize != 10485760 || cfg.Log.Rotation.MaxFiles != 10 {
		t.Fatalf("log: %+v", cfg.Log)
	}
	if !cfg.API.Authentication.Enabled || !cfg.API.Authentication.Sec || cfg.API.Authentication.Type != "bearer" {
		t.Fatalf("authentication: %+v", cfg.API.Authentication)
	}
	if cfg.API.Authentication.Key != `HKCU\Software\VBX\Services\DemoDienst\ApiKey` {
		t.Fatalf("api_key: %q", cfg.API.Authentication.Key)
	}
	if cfg.Program != filepath.Join(dir, "DemoDienst.vbb") {
		t.Fatalf("program: %q", cfg.Program)
	}
	if cfg.Log.File != filepath.Join(dir, "logs", "DemoDienst.log") {
		t.Fatalf("log.file: %q", cfg.Log.File)
	}
}

func TestAPIDefaultBind(t *testing.T) {
	// Die API bindet standardmäßig ausschließlich an localhost.
	if got := DefaultConfig().API.Bind; got != "127.0.0.1:49180" {
		t.Fatalf("Standard-Bind = %q, erwartet 127.0.0.1:49180", got)
	}
}

func TestAPIPermissionsConfig(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "p.vbb")
	if err := os.WriteFile(program, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Ohne permissions-Block bleibt Lesen erlaubt und die Dienststeuerung
	// mangels system_services vollständig gesperrt.
	path := filepath.Join(dir, "default.json")
	content := fmt.Sprintf(`{"name":"x","program":"p.vbb",%s}`, signingFragment())
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.API.Permissions.Read {
		t.Fatal("permissions.read muss standardmäßig true sein")
	}
	if cfg.SystemServices != nil {
		t.Fatal("system_services darf ohne Angabe nicht gesetzt sein")
	}

	// Ausdrückliche Werte werden übernommen.
	path = filepath.Join(dir, "custom.json")
	content = `{
  "name": "x",
  "program": "p.vbb",
  "api": {
    "permissions": {
      "read": false
    }
  }
}`
	content = strings.Replace(content, "{", "{"+signingFragment()+",", 1)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API.Permissions.Read {
		t.Fatal("permissions.read wurde nicht übernommen")
	}
}

// TestSystemServicesConfig prüft die verbindliche Freigabeliste für externe
// Betriebssystemdienste einschließlich der Fehlerfälle aus dem Arbeitsauftrag.
func TestSystemServicesConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.vbb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) (Config, error) {
		t.Helper()
		path := filepath.Join(dir, name)
		content := fmt.Sprintf(`{"name":"x","program":"p.vbb",%s,%s}`, signingFragment(), body)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			return Config{}, err
		}
		return *cfg, nil
	}

	t.Run("gültige Freigaben", func(t *testing.T) {
		cfg, err := write("valid.json", `"system_services":{"allowed":{"Spooler":["start","stop"],"W32Time":["STOP","restart"]}}`)
		if err != nil {
			t.Fatalf("gültige Konfiguration abgelehnt: %v", err)
		}
		if cfg.SystemServices == nil {
			t.Fatal("system_services fehlt")
		}
		actions, ok := cfg.SystemServices.AllowedActions(" spooler ")
		if !ok || len(actions) != 2 {
			t.Fatalf("AllowedActions = %v, %v", actions, ok)
		}
		if _, ok := cfg.SystemServices.AllowedActions("AndererDienst"); ok {
			t.Fatal("nicht aufgeführter Dienst wurde gefunden")
		}
	})

	t.Run("leere Liste erlaubt nichts", func(t *testing.T) {
		cfg, err := write("empty.json", `"system_services":{"allowed":{}}`)
		if err != nil {
			t.Fatalf("leere, aber ausdrückliche Liste wurde abgelehnt: %v", err)
		}
		if _, ok := cfg.SystemServices.AllowedActions("Spooler"); ok {
			t.Fatal("leere Liste lieferte eine Freigabe")
		}
	})

	t.Run("allowed fehlt", func(t *testing.T) {
		if _, err := write("noallowed.json", `"system_services":{}`); err == nil {
			t.Fatal("fehlendes allowed wurde akzeptiert")
		}
		if _, err := write("nullallowed.json", `"system_services":{"allowed":null}`); err == nil {
			t.Fatal("allowed:null wurde akzeptiert")
		}
	})

	t.Run("unbekannte Aktion", func(t *testing.T) {
		_, err := write("action.json", `"system_services":{"allowed":{"Spooler":["delete"]}}`)
		if err == nil || !strings.Contains(err.Error(), "unbekannte Aktion") {
			t.Fatalf("unbekannte Aktion wurde nicht gemeldet: %v", err)
		}
	})

	t.Run("ungültige Dienstnamen", func(t *testing.T) {
		if _, err := write("emptyname.json", `"system_services":{"allowed":{"  ":["start"]}}`); err == nil {
			t.Fatal("leerer Dienstname wurde akzeptiert")
		}
		if _, err := write("crlf.json", `"system_services":{"allowed":{"Spooler\nX":["start"]}}`); err == nil {
			t.Fatal("Dienstname mit Zeilenumbruch wurde akzeptiert")
		}
		if _, err := write("duplicate.json", `"system_services":{"allowed":{"Spooler":["start"],"spooler":["stop"]}}`); err == nil {
			t.Fatal("doppelter Dienstname wurde akzeptiert")
		}
	})

	t.Run("frühere Konfiguration wird abgelehnt", func(t *testing.T) {
		_, err := write("legacy.json", `"api":{"permissions":{"services":{"enabled":true,"start":["Spooler"]}}}`)
		if err == nil || !strings.Contains(err.Error(), "system_services.allowed") {
			t.Fatalf("frühere Dienststeuerung wurde nicht gemeldet: %v", err)
		}
		// Die Nullwerte der früheren Felder bleiben zulässig.
		if _, err := write("legacyzero.json", `"api":{"permissions":{"services":{"enabled":false}}}`); err != nil {
			t.Fatalf("leere frühere Konfiguration wurde abgelehnt: %v", err)
		}
	})
}

func TestServiceName(t *testing.T) {
	cases := map[string]string{
		"C:\\Pfad\\Mein Dienst.vbb": "Mein_Dienst",
		"mein-dienst.vbb":           "mein-dienst",
		"../x.vb":                   "x",
		"":                          "vbxd",
	}
	for in, want := range cases {
		if got := ServiceName(in); got != want {
			t.Errorf("ServiceName(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

// TestNaturalLogSizeConfig prüft natürliche Größenangaben und die
// Rückwärtskompatibilität numerischer Byte-Werte in der Logrotation.
func TestNaturalLogSizeConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.vbb"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(name, maxFileSize string) (*Config, error) {
		t.Helper()
		path := filepath.Join(dir, name)
		content := fmt.Sprintf(`{"name":"x","program":"p.vbb",%s,"log":{"rotation":{"type":"size","max_file_size":%s,"max_files":5}}}`,
			signingFragment(), maxFileSize)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(path)
	}

	valid := map[string]int64{
		"10485760":  10485760,
		`"10MiB"`:   10485760,
		`"10MB"`:    10000000,
		`"1000KB"`:  1000000,
		`"1GiB"`:    1073741824,
		`"1.5MB"`:   1500000,
		`" 10 mb "`: 10000000,
	}
	for value, want := range valid {
		cfg, err := write("valid.json", value)
		if err != nil {
			t.Errorf("max_file_size=%s: unerwarteter Fehler: %v", value, err)
			continue
		}
		if cfg.Log.Rotation.MaxFileSize != want {
			t.Errorf("max_file_size=%s: %d, erwartet %d", value, cfg.Log.Rotation.MaxFileSize, want)
		}
	}

	invalid := []struct {
		value   string
		display string
	}{
		{`"10XB"`, "10XB"},
		{`"abc"`, "abc"},
		{`"0MB"`, "0MB"},
		{`"-10MB"`, "-10MB"},
		{`"10"`, "10"},
		{`0`, "0"},
		{`-10`, "-10"},
	}
	for _, tc := range invalid {
		_, err := write("invalid.json", tc.value)
		if err == nil {
			t.Errorf("max_file_size=%s wurde akzeptiert", tc.value)
			continue
		}
		for _, want := range []string{"log.rotation.max_file_size", "ungültige Größenangabe", tc.display} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("max_file_size=%s: Fehlermeldung %q enthält %q nicht", tc.value, err, want)
			}
		}
	}
}

// TestLogRotationValidation prüft die beiden Rotationsverfahren und ihre
// gegenseitige Abgrenzung.
func TestLogRotationValidation(t *testing.T) {
	cfg := testConfig()
	cfg.Program = filepath.Join(t.TempDir(), "p.vbb")
	if err := os.WriteFile(cfg.Program, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	valid := []logging.Rotation{
		{},
		{Type: "size", MaxFileSize: 1},
		{Type: "size", MaxFileSize: 10485760, MaxFiles: 10},
		{Type: "daily"},
		{Type: "daily", MaxFiles: 3},
	}
	for _, rot := range valid {
		cfg.Log.Rotation = rot
		if err := cfg.Validate(); err != nil {
			t.Errorf("%+v: unerwarteter Fehler: %v", rot, err)
		}
	}

	invalid := []logging.Rotation{
		{MaxFiles: 3},
		{Type: "size"},
		{Type: "size", MaxFileSize: -1},
		{Type: "size", MaxFileSize: 100, MaxFiles: -1},
		{Type: "daily", MaxFileSize: 100},
		{Type: "weekly"},
	}
	for _, rot := range invalid {
		cfg.Log.Rotation = rot
		if err := cfg.Validate(); err == nil {
			t.Errorf("%+v: Fehler erwartet", rot)
		}
	}
}
