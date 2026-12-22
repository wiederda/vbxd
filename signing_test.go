package vbxd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"

	"vbx-core/bytecode"
	"vbx-core/jit"
	"vbx-core/vbbsign"
)

// Die Tests in dieser Datei bilden die Abnahmekriterien aus
// "Arbeitsauftrag – vbxd: Signierung und Verifikation von VBB-Dateien.md"
// ab. Jeder Test verwendet einen echten ML-DSA-65-Schlüssel im Format der
// vorhandenen PQC-Signierungsinfrastruktur (id_sig / id_sig.pub).

// testPublisherDir enthält den Signaturschlüssel des Testherausgebers. Er wird
// in TestMain angelegt und nach dem Testlauf gelöscht.
var testPublisherDir string

// setupTestPublisher erzeugt das Schlüsselpaar des Testherausgebers.
func setupTestPublisher() error {
	dir, err := os.MkdirTemp("", "vbxd-signatur-")
	if err != nil {
		return err
	}
	if err := writeSignIdentity(dir); err != nil {
		os.RemoveAll(dir)
		return err
	}
	testPublisherDir = dir
	return nil
}

// writeSignIdentity legt id_sig und id_sig.pub im Format von
// pqc.SetupSignIdentity an (Base64, unverschlüsselt).
func writeSignIdentity(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	pub, priv, err := mldsa65.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privBytes, err := priv.MarshalBinary()
	if err != nil {
		return err
	}
	pubBytes, err := pub.MarshalBinary()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, vbbsign.PrivateKeyName), []byte(base64.StdEncoding.EncodeToString(privBytes)), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, vbbsign.PublicKeyName), []byte(base64.StdEncoding.EncodeToString(pubBytes)), 0o644)
}

// testConfig liefert eine Standardkonfiguration, die dem Testherausgeber
// vertraut.
func testConfig() Config {
	cfg := DefaultConfig()
	cfg.Signing.TrustedKeys = []string{testPublisherDir}
	return cfg
}

// signProgram signiert eine .vbb mit dem Testherausgeber.
func signProgram(t *testing.T, program string) {
	t.Helper()
	signProgramWith(t, program, testPublisherDir)
}

// signProgramWith signiert mit dem Schlüssel im angegebenen Ordner.
func signProgramWith(t *testing.T, program, keyDir string) {
	t.Helper()
	signer, err := vbbsign.LoadSigner(keyDir, "")
	if err != nil {
		t.Fatalf("Signaturschlüssel laden: %v", err)
	}
	if err := vbbsign.SignFile(program, signer); err != nil {
		t.Fatalf("Signieren: %v", err)
	}
}

// signingFragment liefert den signing-Block für Testkonfigurationsdateien.
func signingFragment() string {
	return fmt.Sprintf(`"signing": {"trusted_keys": [%q]}`, testPublisherDir)
}

// signingProgram übersetzt ein minimales Dienstprogramm, dessen Hauptteil und
// OnStart je eine Zeile in die Markierungsdatei schreiben. Die Datei macht
// sichtbar, ob vor der Signaturprüfung Programmcode ausgeführt wurde.
func signingProgram(t *testing.T, marker string) string {
	t.Helper()
	src := fmt.Sprintf(`
file.AppendLine("%s", "hauptteil")

Sub OnStart()
    file.AppendLine("%s", "start")
End Sub

Sub OnStop()
    file.AppendLine("%s", "stop")
End Sub
`, filepath.ToSlash(marker), filepath.ToSlash(marker), filepath.ToSlash(marker))
	return buildProgramUnsigned(t, src, bytecode.ModeService)
}

// startSigningRuntime startet eine Runtime für das Programm. Der Rückgabewert
// ist der Startfehler; bei Erfolg wird die Runtime beendet.
func startSigningRuntime(t *testing.T, cfg Config, program string) error {
	t.Helper()
	cfg.Program = program
	log := testLogger(t)
	defer log.Close()
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		return err
	}
	if err := rt.Start(context.Background()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	return nil
}

// TestSignedProgramAccepted ist Abnahmefall 2: VBXD akzeptiert eine gültig
// signierte Datei eines vertrauenswürdigen Herausgebers und führt sie aus.
func TestSignedProgramAccepted(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ablauf.txt")
	program := signingProgram(t, marker)
	signProgram(t, program)

	if err := startSigningRuntime(t, testConfig(), program); err != nil {
		t.Fatalf("Start abgelehnt: %v", err)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("Programm wurde nicht ausgeführt: %v", err)
	}
	if !strings.Contains(string(data), "hauptteil") || !strings.Contains(string(data), "start") {
		t.Fatalf("Ablauf unerwartet: %q", data)
	}
}

// TestDefaultKeyDirTrusted belegt den automatischen Weg: Ohne
// signing.trusted_keys prüft VBXD gegen den öffentlichen Schlüssel im festen
// Signaturverzeichnis.
func TestDefaultKeyDirTrusted(t *testing.T) {
	t.Setenv(vbbsign.KeyDirEnv, testPublisherDir)
	marker := filepath.Join(t.TempDir(), "ablauf.txt")
	program := signingProgram(t, marker)
	signProgram(t, program)

	if err := startSigningRuntime(t, DefaultConfig(), program); err != nil {
		t.Fatalf("Start abgelehnt: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("Programm wurde nicht ausgeführt: %v", err)
	}
}

// TestDefaultKeyDirMissingKey lehnt den Start ab, wenn im festen
// Signaturverzeichnis kein öffentlicher Schlüssel liegt.
func TestDefaultKeyDirMissingKey(t *testing.T) {
	t.Setenv(vbbsign.KeyDirEnv, t.TempDir())
	marker := filepath.Join(t.TempDir(), "ablauf.txt")
	program := signingProgram(t, marker)
	signProgram(t, program)

	if err := startSigningRuntime(t, DefaultConfig(), program); err == nil {
		t.Fatal("Start ohne öffentlichen Schlüssel wurde erlaubt")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Programmcode wurde ohne gültigen Herausgeberschlüssel ausgeführt")
	}
}

// TestSignatureRejections fasst die Abnahmefälle 3 bis 7 und 9 zusammen: Jede
// Abweichung führt zur Ablehnung, und es wird kein Programmcode ausgeführt.
func TestSignatureRejections(t *testing.T) {
	foreignDir := t.TempDir()
	if err := writeSignIdentity(foreignDir); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		change func(t *testing.T, program string)
		want   error
	}{
		{
			name: "Manipulation am Inhalt",
			change: func(t *testing.T, program string) {
				data, err := os.ReadFile(program)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(program, append(data, 'x'), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: vbbsign.ErrPublisherUntrusted,
		},
		{
			name: "ungültige Signatur",
			change: func(t *testing.T, program string) {
				other := filepath.Join(t.TempDir(), "andere.vbb")
				if err := os.WriteFile(other, []byte("anderer Inhalt"), 0o644); err != nil {
					t.Fatal(err)
				}
				signProgram(t, other)
				sig, err := os.ReadFile(vbbsign.SignaturePath(other))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(vbbsign.SignaturePath(program), sig, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: vbbsign.ErrPublisherUntrusted,
		},
		{
			name: "fremder Herausgeber",
			change: func(t *testing.T, program string) {
				signProgramWith(t, program, foreignDir)
			},
			want: vbbsign.ErrPublisherUntrusted,
		},
		{
			name: "fehlende Signatur",
			change: func(t *testing.T, program string) {
				if err := os.Remove(vbbsign.SignaturePath(program)); err != nil {
					t.Fatal(err)
				}
			},
			want: vbbsign.ErrSignatureMissing,
		},
		{
			name: "beschädigte Signatur",
			change: func(t *testing.T, program string) {
				if err := os.WriteFile(vbbsign.SignaturePath(program), []byte("keine gültige Signatur!"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: vbbsign.ErrSignatureCorrupt,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "ablauf.txt")
			program := signingProgram(t, marker)
			signProgram(t, program)
			tc.change(t, program)

			err := startSigningRuntime(t, testConfig(), program)
			if err == nil {
				t.Fatal("Datei wurde trotz ungültiger Signatur ausgeführt")
			}
			if !strings.Contains(err.Error(), "Signaturprüfung fehlgeschlagen") {
				t.Fatalf("Fehler nennt die Signaturprüfung nicht: %v", err)
			}
			if tc.want != nil && !strings.Contains(err.Error(), tc.want.Error()) {
				t.Fatalf("Fehler = %v, erwartet %v", err, tc.want)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				data, _ := os.ReadFile(marker)
				t.Fatalf("Programmcode wurde vor der Signaturprüfung ausgeführt: %q", data)
			}
		})
	}
}

// TestSigningCannotBeBypassed ist Abnahmefall 8: Ohne Vertrauensanker gibt es
// keinen Start, unabhängig von weiteren Konfigurationsfeldern.
func TestSigningCannotBeBypassed(t *testing.T) {
	// Leeres festes Signaturverzeichnis: der automatische Rückgriff findet
	// keinen öffentlichen Schlüssel.
	t.Setenv(vbbsign.KeyDirEnv, t.TempDir())

	marker := filepath.Join(t.TempDir(), "ablauf.txt")
	program := signingProgram(t, marker)
	signProgram(t, program)

	// NewRuntime lehnt eine Konfiguration ohne verfügbaren Herausgeberschlüssel
	// ab.
	cfg := DefaultConfig()
	cfg.Program = program
	log := testLogger(t)
	defer log.Close()
	if _, err := NewRuntime(&cfg, log); err == nil {
		t.Fatal("Konfiguration ohne Herausgeberschlüssel wurde angenommen")
	}

	// Auch eine Datei mit einem versuchten Abschaltfeld bleibt ohne
	// Vertrauensanker ungültig.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	content := fmt.Sprintf(`{"name":"x","program":%q,"signing":{"disabled":true,"trusted_keys":[]}}`, program)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("Konfiguration mit leerem trust und Abschaltfeld wurde angenommen")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Programmcode wurde trotz fehlender Prüfung ausgeführt")
	}

	// Ein unbekannter Herausgeberpfad ist ebenfalls ein Fehler.
	content = fmt.Sprintf(`{"name":"x","program":%q,"signing":{"trusted_keys":[%q]}}`,
		program, filepath.Join(dir, "fehlt.pub"))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("unbekannter Herausgeberschlüssel wurde angenommen")
	}
}

// TestPublicKeyNextToExecutable prüft den zweiten zulässigen Ablageort: Ohne
// VBX_SIGN_DIR gilt ausschließlich das Verzeichnis der VBXD-EXE.
func TestPublicKeyNextToExecutable(t *testing.T) {
	t.Setenv(vbbsign.KeyDirEnv, "")
	loc, err := vbbsign.LocatePublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if loc.Source != "EXE-Verzeichnis" {
		t.Fatalf("Quelle = %q", loc.Source)
	}
	pub, err := os.ReadFile(filepath.Join(testPublisherDir, vbbsign.PublicKeyName))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(loc.Dir, vbbsign.PublicKeyName)
	if _, err := os.Stat(target); err == nil {
		t.Skipf("%s existiert bereits", target)
	}
	if err := os.WriteFile(target, pub, 0o644); err != nil {
		t.Fatalf("Schlüssel neben die EXE legen: %v", err)
	}
	defer os.Remove(target)

	cfg := DefaultConfig()
	cfg.Program = "program.vbb"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Schlüssel neben der EXE wurde nicht akzeptiert: %v", err)
	}
}

// TestSignDirSetWithoutKeyDoesNotFallBack belegt, dass ein gesetztes
// VBX_SIGN_DIR ohne gültigen Schlüssel nicht ersatzweise im EXE-Verzeichnis
// sucht.
func TestSignDirSetWithoutKeyDoesNotFallBack(t *testing.T) {
	empty := t.TempDir()
	t.Setenv(vbbsign.KeyDirEnv, empty)
	cfg := DefaultConfig()
	src, err := cfg.TrustedKeySource()
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Entries) != 1 || src.Entries[0] != empty {
		t.Fatalf("Vertrauensanker = %v, erwartet nur %q", src.Entries, empty)
	}
	if src.Origin != vbbsign.KeyDirEnv {
		t.Fatalf("Quelle = %q", src.Origin)
	}
}

// TestKeyErrorsNamePathAndCause prüft, dass eine nicht lesbare oder ungültige
// Schlüsseldatei mit Quelle, Verzeichnis, Datei und Ursache gemeldet wird.
func TestKeyErrorsNamePathAndCause(t *testing.T) {
	t.Run("nicht lesbar", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(vbbsign.KeyDirEnv, dir)
		// Ein Verzeichnis an Stelle der Datei lässt sich nicht als
		// Schlüssel lesen.
		if err := os.Mkdir(filepath.Join(dir, vbbsign.PublicKeyName), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := DefaultConfig()
		cfg.Program = "program.vbb"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("nicht lesbarer Schlüssel wurde akzeptiert")
		}
		for _, want := range []string{vbbsign.KeyDirEnv, dir, vbbsign.PublicKeyName, "Ursache"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("Fehler enthält %q nicht: %v", want, err)
			}
		}
	})

	t.Run("ungültig", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(vbbsign.KeyDirEnv, dir)
		if err := os.WriteFile(filepath.Join(dir, vbbsign.PublicKeyName), []byte("AAAA"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := DefaultConfig()
		cfg.Program = "program.vbb"
		err := cfg.Validate()
		if err == nil {
			t.Fatal("ungültiger Schlüssel wurde akzeptiert")
		}
		for _, want := range []string{dir, vbbsign.PublicKeyName, "Ursache"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("Fehler enthält %q nicht: %v", want, err)
			}
		}
	})
}

// TestUnsignedProgramStillRunsUnderVBXR ist Abnahmefall 10: Die JIT-Ladefunktion
// bleibt unverändert nutzbar; VBXR benötigt keine Signatur.
func TestUnsignedProgramStillRunsUnderVBXR(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ablauf.txt")
	program := signingProgram(t, marker)
	// Keine Signatur: jit.LoadRunFile muss die Datei weiterhin laden können.
	data, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if _, prog, err := jit.LoadRunFile(bytes.NewReader(data)); err != nil || prog == nil {
		t.Fatalf("VBXR-Ladeweg abgelehnt: %v", err)
	}
}
