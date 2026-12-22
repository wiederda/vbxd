package service

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"

	"vbx-core/vbbsign"
)

func writeTestConfig(t *testing.T, dir, name string) string {
	t.Helper()
	program := filepath.Join(dir, "program.vbb")
	if err := os.WriteFile(program, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	keyDir := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, _, err := mldsa65.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubBytes, err := pub.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keyDir, vbbsign.PublicKeyName),
		[]byte(base64.StdEncoding.EncodeToString(pubBytes)), 0o644); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, name+".json")
	content := fmt.Sprintf(`{"name":%q,"program":"program.vbb","signing":{"trusted_keys":[%q]}}`,
		name, keyDir)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadServiceConfigExplicitPath(t *testing.T) {
	dir := t.TempDir()
	explicitPath := writeTestConfig(t, dir, "Argument")
	// VBXD_CONFIG wird nicht mehr als Startkonfiguration ausgewertet.
	t.Setenv("VBXD_CONFIG", writeTestConfig(t, t.TempDir(), "Umgebung"))

	cfg, used, err := loadServiceConfig("", explicitPath)
	if err != nil {
		t.Fatal(err)
	}
	if used != explicitPath {
		t.Fatalf("verwendeter Pfad = %q, erwartet %q", used, explicitPath)
	}
	if cfg.Name != "Argument" {
		t.Fatalf("Name = %q", cfg.Name)
	}
}

func TestLoadServiceConfigRequiresNameOrPath(t *testing.T) {
	t.Setenv("VBXD_CONFIG", writeTestConfig(t, t.TempDir(), "Umgebung"))
	if _, _, err := loadServiceConfig("", ""); err == nil {
		t.Fatal("ohne Name und Pfad wurde ein Fehler erwartet")
	}
}
