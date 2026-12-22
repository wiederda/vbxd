package vbxd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vbx-core/value"
)

// readTimerLines liest die Ereignisdatei als einzelne Zeilen.
func readTimerLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatalf("Ereignisdatei lesen: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// TestHasMutableBuiltinArg stellt sicher, dass nur skalare Argumente den
// Interpreter-Mutex an Blockierstellen freigeben dürfen. Arrays, Maps,
// Objekte und Bytes sind Referenzen in die globale Umgebung.
func TestHasMutableBuiltinArg(t *testing.T) {
	scalars := []value.Value{
		value.NumVal(1),
		value.StrVal("x"),
		value.BoolVal(true),
		value.NullVal(),
		value.NilValue,
		value.ErrorVal("fehler"),
	}
	if hasMutableBuiltinArg(scalars) {
		t.Fatal("skalare Argumente wurden als veränderlich erkannt")
	}

	mutables := []value.Value{
		{Kind: value.KindArr},
		{Kind: value.KindArr2D},
		{Kind: value.KindObj},
		{Kind: value.KindMap},
		{Kind: value.KindBytes},
	}
	for _, arg := range mutables {
		if !hasMutableBuiltinArg([]value.Value{arg}) {
			t.Errorf("Kind %v wurde nicht als veränderlich erkannt", arg.Kind)
		}
	}
}

// TestTimerSameTimerCallbacksDoNotOverlap prüft zwei Eigenschaften desselben
// Timers: Seine Rückrufe laufen nie gleichzeitig, und ein überlaufender
// Ticker-Puffer erzeugt keinen Nachhol-Schwall. Der Handler dauert länger als
// das Intervall; die Logzeilen müssen deshalb strikt start/end wechseln und
// die Zahl der Rückrufe muss weit unter der Zahl der Ticks bleiben.
func TestTimerSameTimerCallbacksDoNotOverlap(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "same-timer.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", 20)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "start")
    timer.Delay(150)
    file.AppendLine("%s", "end")
End Sub

Sub OnStop()
End Sub
`, out, out))

	rt := startTimerService(t, "same-timer", program, 3000)
	time.Sleep(1100 * time.Millisecond)
	shutdownTimerService(t, rt)

	lines := readTimerLines(t, out)
	if len(lines) < 4 {
		t.Fatalf("zu wenige Ereignisse: %q", lines)
	}
	if len(lines)%2 != 0 {
		t.Fatalf("unvollständiges start/end-Paar: %q", lines)
	}
	for i := 0; i < len(lines); i += 2 {
		if lines[i] != "start" || lines[i+1] != "end" {
			t.Fatalf("Rückrufe desselben Timers überlappen: %q", lines)
		}
	}

	// Bei 150 ms Handlerdauer und 20 ms Intervall sind in gut einer Sekunde
	// höchstens etwa sieben Rückrufe möglich. Bei einem unbegrenzten
	// Nachholen der übersprungenen Ticks wären es rund fünfzig.
	if pairs := len(lines) / 2; pairs > 9 {
		t.Fatalf("%d Rückrufe deuten auf einen Tick-Rückstau hin: %q", pairs, lines)
	}
}

// TestTimerRestartDoesNotOverlapRunningCallback prüft, dass ein erneuter
// Start desselben Namens keinen zweiten Rückruf neben einem noch laufenden
// beginnt. Der Timer "tick" läuft länger als sein Intervall, während der
// Timer "restart" ihn fortwährend neu startet. Die Logzeilen müssen strikt
// start/end wechseln; andernfalls laufen zwei Generationen unter demselben
// Namen gleichzeitig.
func TestTimerRestartDoesNotOverlapRunningCallback(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "restart-overlap.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", 20)
    timer.Start("restart", 60)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "tick-start")
    timer.Delay(200)
    file.AppendLine("%s", "tick-end")
End Sub

Sub OnTimer_restart()
    timer.Start("tick", 20)
End Sub

Sub OnStop()
End Sub
`, out, out))

	rt := startTimerService(t, "restart-overlap", program, 3000)
	waitFor(t, 3*time.Second, func() bool {
		return timerLogLines(t, out) >= 4
	})
	shutdownTimerService(t, rt)

	lines := readTimerLines(t, out)
	if len(lines) < 4 {
		t.Fatalf("zu wenige Ereignisse: %q", lines)
	}
	if len(lines)%2 != 0 {
		t.Fatalf("unvollständiges start/end-Paar: %q", lines)
	}
	for i := 0; i < len(lines); i += 2 {
		if lines[i] != "tick-start" || lines[i+1] != "tick-end" {
			t.Fatalf("Rückrufe nach Neustart überlappen: %q", lines)
		}
	}
}

// TestTimerMaxConcurrentLimitsCallbacks prüft, dass timers.max_concurrent
// tatsächlich wirkt: Bei Limit 1 darf ein Rückruf erst beginnen, nachdem der
// vorige beendet ist, auch wenn drei Timer gleichzeitig auslösen.
func TestTimerMaxConcurrentLimitsCallbacks(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "max-concurrent.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("a", 10, True)
    timer.Start("b", 10, True)
    timer.Start("c", 10, True)
End Sub

Sub OnTimer_a()
    file.AppendLine("%s", "start-a")
    timer.Delay(120)
    file.AppendLine("%s", "end-a")
End Sub

Sub OnTimer_b()
    file.AppendLine("%s", "start-b")
    timer.Delay(120)
    file.AppendLine("%s", "end-b")
End Sub

Sub OnTimer_c()
    file.AppendLine("%s", "start-c")
    timer.Delay(120)
    file.AppendLine("%s", "end-c")
End Sub

Sub OnStop()
End Sub
`, out, out, out, out, out, out))

	rt := startTimerService(t, "max-concurrent", program, 3000, func(cfg *Config) {
		cfg.Timers.MaxConcurrent = 1
	})
	waitFor(t, 3*time.Second, func() bool {
		return timerLogLines(t, out) >= 6
	})
	shutdownTimerService(t, rt)

	lines := readTimerLines(t, out)
	if len(lines) < 6 {
		t.Fatalf("zu wenige Ereignisse: %q", lines)
	}
	if len(lines)%2 != 0 {
		t.Fatalf("unvollständiges start/end-Paar: %q", lines)
	}
	for i := 0; i < len(lines); i += 2 {
		start := strings.TrimPrefix(lines[i], "start-")
		end := strings.TrimPrefix(lines[i+1], "end-")
		if !strings.HasPrefix(lines[i], "start-") || !strings.HasPrefix(lines[i+1], "end-") || start != end {
			t.Fatalf("Rückrufe überlappen trotz max_concurrent=1: %q", lines)
		}
	}
}

// TestShutdownEndsTimerGoroutines prüft, dass nach dem Herunterfahren keine
// Timer-Goroutine mehr läuft. OnStop wird erst nach waitTimers aufgerufen;
// damit ist die WaitGroup zu diesem Zeitpunkt bereits abgearbeitet.
func TestShutdownEndsTimerGoroutines(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "shutdown-goroutines.txt"))

	program := buildProgram(t, fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.Start("tick", 20)
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "handler-start")
    timer.Delay(200)
    file.AppendLine("%s", "handler-end")
End Sub

Sub OnStop()
    file.AppendLine("%s", "stop")
End Sub
`, out, out, out))

	rt := startTimerService(t, "shutdown-goroutines", program, 3000)
	waitFor(t, 2*time.Second, func() bool {
		data, err := os.ReadFile(filepath.FromSlash(out))
		return err == nil && strings.Contains(string(data), "handler-start")
	})

	shutdownTimerService(t, rt)

	done := make(chan struct{})
	go func() {
		rt.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Timer-Goroutinen liefen nach Shutdown weiter")
	}
}
