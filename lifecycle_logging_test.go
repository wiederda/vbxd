package vbxd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vbxd/logging"
)

func TestLifecycleLoggingWithoutOptionalProcedures(t *testing.T) {
	for _, reason := range []string{ReasonStop, ReasonShutdown} {
		t.Run(reason, func(t *testing.T) {
			program := buildProgram(t, `
Sub OnStart()
    Dim n = 1
End Sub
Sub OnStop()
    Dim n = 2
End Sub
`)
			cfg := testConfig()
			cfg.Name = "lifecycle-test"
			cfg.Program = program
			path := filepath.Join(t.TempDir(), "service.log")
			log, err := logging.New(logging.Options{Level: "critical", File: path})
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			rt, err := NewRuntime(&cfg, log)
			if err != nil {
				t.Fatal(err)
			}
			if err := rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := rt.Shutdown(context.Background(), reason); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			start := strings.Index(text, "wurde erfolgreich gestartet")
			end := strings.Index(text, "wurde beendet ("+reason+")")
			if start < 0 || end <= start {
				t.Fatalf("Lifecycle-Meldungen fehlen oder sind falsch sortiert: %s", text)
			}
			if got := strings.Contains(text, "System-Shutdown"); got != (reason == ReasonShutdown) {
				t.Fatalf("System-Shutdown-Meldung = %v bei %s: %s", got, reason, text)
			}
		})
	}
}
