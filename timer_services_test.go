package vbxd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Die Tests in dieser Datei bilden die Abnahmekriterien aus
// "Entwicklungsanforderungen - Timer.md" ab: Mehrere Dienste laufen
// gleichzeitig, verwenden gleiche Timernamen und dürfen sich gegenseitig nicht
// beeinflussen.
//
// Ein Dienst entspricht einer Runtime. Die Runtimes laufen im Test im selben
// Prozess; für Zeitplan und Auslöseschleifen ist das strenger als der reale
// Betrieb, in dem jeder Dienst ein eigener Prozess ist. Der prozessweite Host
// ist nicht Gegenstand dieser Tests; im realen Betrieb gehört er durch die
// Prozesstrennung trotzdem eindeutig zu einem Dienst.

// startTimerService startet eine Runtime für das angegebene Programm.
// Optionale adjust-Funktionen ändern die Konfiguration vor dem Start (z. B.
// timers.max_concurrent).
func startTimerService(t *testing.T, name, program string, shutdownTimeoutMs int, adjust ...func(*Config)) *Runtime {
	t.Helper()
	cfg := testConfig()
	cfg.Name = name
	cfg.Program = program
	cfg.ShutdownTimeout = shutdownTimeoutMs
	for _, fn := range adjust {
		fn(&cfg)
	}

	log := testLogger(t)
	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		log.Close()
		t.Fatalf("%s: NewRuntime: %v", name, err)
	}
	if err := rt.Start(context.Background()); err != nil {
		log.Close()
		t.Fatalf("%s: Start: %v", name, err)
	}
	t.Cleanup(func() {
		shutdownTimerService(t, rt)
		log.Close()
	})
	return rt
}

// shutdownTimerService beendet eine Runtime. Mehrfache Aufrufe sind zulässig,
// weil Shutdown nach dem ersten Aufruf sofort zurückkehrt.
func shutdownTimerService(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// timerLogLines zählt die Zeilen einer Ereignisdatei. Eine noch nicht
// angelegte Datei hat null Zeilen.
func timerLogLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(path))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatalf("Ereignisdatei lesen: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0
	}
	return len(strings.Split(text, "\n"))
}

// TestTimerTwoServicesSameNameAreIndependent prüft Abnahmekriterium 1 und 2:
// Zwei gleichzeitig laufende Dienste besitzen Timer mit identischem Namen und
// Intervall. Beide Timer müssen unabhängig voneinander ausgelöst werden; der
// gleiche Name darf keinen dienstübergreifenden Konflikt erzeugen.
func TestTimerTwoServicesSameNameAreIndependent(t *testing.T) {
	const intervalMs = 40

	outA := filepath.ToSlash(filepath.Join(t.TempDir(), "service-a.txt"))
	outB := filepath.ToSlash(filepath.Join(t.TempDir(), "service-b.txt"))

	programA := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", %d)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "a")
End Sub

Sub OnStop()
End Sub
`, intervalMs, outA))

	programB := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", %d)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "b")
End Sub

Sub OnStop()
End Sub
`, intervalMs, outB))

	startTimerService(t, "service-a", programA, 3000)
	startTimerService(t, "service-b", programB, 3000)

	// Bei 40 ms Intervall sind in 500 ms deutlich mehr als zwei Auslösungen je
	// Dienst zu erwarten. Ein gemeinsamer, dienstübergreifender Zeitplan würde
	// die Zahl halbieren oder einen Dienst ganz unterdrücken.
	waitFor(t, 3*time.Second, func() bool {
		return timerLogLines(t, outA) >= 3 && timerLogLines(t, outB) >= 3
	})

	if got := timerLogLines(t, outA); got < 3 {
		t.Fatalf("Dienst A löste nur %d-mal aus", got)
	}
	if got := timerLogLines(t, outB); got < 3 {
		t.Fatalf("Dienst B löste nur %d-mal aus", got)
	}

	// Jeder Timer muss ausschließlich im eigenen Dienst gelaufen sein.
	if data, err := os.ReadFile(filepath.FromSlash(outA)); err != nil {
		t.Fatal(err)
	} else if strings.Contains(strings.TrimSpace(string(data)), "b") {
		t.Fatalf("Dienst A enthält Auslösungen von Dienst B: %q", data)
	}
	if data, err := os.ReadFile(filepath.FromSlash(outB)); err != nil {
		t.Fatal(err)
	} else if strings.Contains(strings.TrimSpace(string(data)), "a") {
		t.Fatalf("Dienst B enthält Auslösungen von Dienst A: %q", data)
	}
}

// TestTimerLongHandlerDoesNotDelayOtherService prüft Abnahmekriterium 3: Ein
// mehrsekündiger Timer-Handler in Dienst A darf die Timer von Dienst B nicht
// verzögern. Der Handler blockiert über eine Sekunde; Dienst B muss
// währenddessen weiter auslösen.
func TestTimerLongHandlerDoesNotDelayOtherService(t *testing.T) {
	const (
		slowIntervalMs = 50
		tickIntervalMs = 40
		handlerDelayMs = 1200
	)

	outA := filepath.ToSlash(filepath.Join(t.TempDir(), "slow-a.txt"))
	outB := filepath.ToSlash(filepath.Join(t.TempDir(), "tick-b.txt"))

	// Dienst A: Der einmalige Handler blockiert den Dienst über eine Sekunde.
	// Das entspricht einem länger laufenden Datei-, Netzwerk- oder
	// Datenbankzugriff.
	programA := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", %d, True)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "handler-start")
    timer.Delay(%d)
    file.AppendLine("%s", "handler-end")
End Sub

Sub OnStop()
End Sub
`, slowIntervalMs, outA, handlerDelayMs, outA))

	programB := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", %d)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "b")
End Sub

Sub OnStop()
End Sub
`, tickIntervalMs, outB))

	startTimerService(t, "slow-service", programA, 5000)
	startTimerService(t, "fast-service", programB, 3000)

	// Erst wenn Dienst A seinen blockierenden Handler begonnen hat, ist die
	// Unabhängigkeit von Dienst B aussagekräftig.
	waitFor(t, 2*time.Second, func() bool {
		data, err := os.ReadFile(filepath.FromSlash(outA))
		return err == nil && strings.Contains(string(data), "handler-start")
	})

	// Dienst A hält seinen Rückruf nun über eine Sekunde. Dienst B muss in
	// diesem Fenster weiterlaufen: bei 40 ms sind mindestens drei Auslösungen
	// zu erwarten. Eine gemeinsame Ausführungsschleife würde Dienst B für die
	// gesamte Handlerdauer anhalten.
	waitFor(t, 2*time.Second, func() bool {
		return timerLogLines(t, outB) >= 3
	})
	if got := timerLogLines(t, outB); got < 3 {
		t.Fatalf("Dienst B wurde durch den Handler von Dienst A blockiert (%d Auslösungen)", got)
	}
	if data, err := os.ReadFile(filepath.FromSlash(outA)); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(data), "handler-end") {
		t.Fatalf("Dienst A hat seinen blockierenden Handler bereits beendet: %q", data)
	}
}

// TestTimerLongHandlerDoesNotDelayOtherTimerWithinService prüft die offene
// Prüfung "mehrere gleichzeitig ausgelöste Timer innerhalb eines Dienstes":
// Ein langer Handler eines Timers darf die übrigen Timer desselben Dienstes
// nicht anhalten. Der lange Handler blockiert in timer.Delay; ein zweiter
// Timer muss währenddessen weiter auslösen.
func TestTimerLongHandlerDoesNotDelayOtherTimerWithinService(t *testing.T) {
	const (
		slowIntervalMs = 30
		tickIntervalMs = 30
		handlerDelayMs = 1500
	)

	slowOut := filepath.ToSlash(filepath.Join(t.TempDir(), "slow.txt"))
	fastOut := filepath.ToSlash(filepath.Join(t.TempDir(), "fast.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("slow", %d, True)
    timer.Start("fast", %d)
End Sub

Sub OnTimer_slow()
    file.AppendLine("%s", "slow-start")
    timer.Delay(%d)
    file.AppendLine("%s", "slow-end")
End Sub

Sub OnTimer_fast()
    file.AppendLine("%s", "fast")
End Sub

Sub OnStop()
End Sub
`, slowIntervalMs, tickIntervalMs, slowOut, handlerDelayMs, slowOut, fastOut))

	startTimerService(t, "within-service", program, 5000)

	// Warten, bis der lange Handler läuft.
	waitFor(t, 2*time.Second, func() bool {
		data, err := os.ReadFile(filepath.FromSlash(slowOut))
		return err == nil && strings.Contains(string(data), "slow-start")
	})

	base := timerLogLines(t, fastOut)
	// Bei 30 ms Intervall müssen innerhalb des 1,5-s-Handlers deutlich mehr als
	// drei Auslösungen des zweiten Timers erfolgen. Wären die Timer serialisiert,
	// käme der zweite Timer erst nach dem Ende des Handlers zum Zug.
	waitFor(t, 1200*time.Millisecond, func() bool {
		return timerLogLines(t, fastOut) >= base+4
	})
	if got := timerLogLines(t, fastOut); got < base+4 {
		t.Fatalf("zweiter Timer wurde durch den langen Handler blockiert (%d Auslösungen)", got-base)
	}

	// Der lange Handler darf währenddessen noch nicht beendet sein.
	if data, err := os.ReadFile(filepath.FromSlash(slowOut)); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(data), "slow-end") {
		t.Fatalf("langer Handler war vorzeitig beendet: %q", data)
	}

	// Am Ende muss der lange Handler regulär abschließen (kein Deadlock).
	waitFor(t, 3*time.Second, func() bool {
		data, err := os.ReadFile(filepath.FromSlash(slowOut))
		return err == nil && strings.Contains(string(data), "slow-end")
	})
}

// TestShutdownWaitsForRunningTimerHandler prüft die offene Prüfung "Stoppen
// eines Dienstes während eines laufenden Timer-Handlers": Der Handler darf
// nicht abgeschnitten werden, OnStop läuft nach seinem Ende, und Shutdown
// bleibt innerhalb des konfigurierten Timeouts.
func TestShutdownWaitsForRunningTimerHandler(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "shutdown.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", 20, True)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "handler-start")
    timer.Delay(500)
    file.AppendLine("%s", "handler-end")
End Sub

Sub OnStop()
    file.AppendLine("%s", "stop")
End Sub
`, out, out, out))

	rt := startTimerService(t, "shutdown-handler", program, 3000)
	waitFor(t, 2*time.Second, func() bool {
		data, err := os.ReadFile(filepath.FromSlash(out))
		return err == nil && strings.Contains(string(data), "handler-start")
	})

	start := time.Now()
	shutdownTimerService(t, rt)
	elapsed := time.Since(start)
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("Shutdown dauerte %s", elapsed)
	}

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	end, stop := -1, -1
	for i, line := range lines {
		if line == "handler-end" && end < 0 {
			end = i
		}
		if line == "stop" && stop < 0 {
			stop = i
		}
	}
	if end < 0 || stop < 0 || stop < end {
		t.Fatalf("OnStop lief vor dem Ende des Handlers: %q", lines)
	}
}

// TestTimerRestartsAfterServiceRestart prüft Abnahmekriterium 4: Nach einem
// Dienstneustart werden die Timer erneut über OnStart initialisiert und lösen
// wieder aus. Der Neustart entspricht dem realen Betrieb, in dem VBXD einen
// neuen Prozess und damit eine neue Runtime erhält.
func TestTimerRestartsAfterServiceRestart(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "restart.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    file.AppendLine("%s", "start")
    timer.Start("tick", 40)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "tick")
End Sub

Sub OnStop()
    file.AppendLine("%s", "stop")
End Sub
`, out, out, out))

	first := startTimerService(t, "restart-service", program, 3000)
	waitFor(t, 3*time.Second, func() bool {
		return timerLogLines(t, out) >= 3
	})
	shutdownTimerService(t, first)
	before := timerLogLines(t, out)

	// Neustart: neue Runtime, gleiche Programmdatei.
	second := startTimerService(t, "restart-service", program, 3000)
	waitFor(t, 3*time.Second, func() bool {
		return timerLogLines(t, out) > before+2
	})
	shutdownTimerService(t, second)

	data, err := os.ReadFile(filepath.FromSlash(out))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < before+3 {
		t.Fatalf("Timer nach Neustart nicht neu gestartet: %q", lines)
	}

	// Zwei start-Einträge belegen die erneute Initialisierung über OnStart.
	starts := 0
	for _, line := range lines {
		if line == "start" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("OnStart wurde %d-mal ausgeführt, erwartet 2: %q", starts, lines)
	}
}
