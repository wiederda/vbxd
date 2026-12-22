package vbxd

import "time"

// Tägliche zeitgesteuerte Timer.
//
// Ein täglicher Timer wird jeden Tag zur festgelegten lokalen Uhrzeit
// ausgelöst, unabhängig davon, wann der Dienst gestartet wurde. Maßgeblich ist
// die lokale Systemzeit des Servers.
//
// Verhalten bei der Zeitumstellung:
//   - Wird die Uhrzeit vor der Sommerzeit vorgestellt und existiert sie an
//     diesem Tag nicht, wird sie auf den nächstmöglichen Zeitpunkt danach
//     verschoben (z. B. 02:30 -> 03:30) und einmal ausgeführt.
//   - Kommt die Uhrzeit beim Zurückstellen doppelt vor, wird genau einer der
//     beiden Zeitpunkte verwendet. Zusätzlich merkt sich die Auslöseschleife
//     das Datum des letzten Laufs, sodass es an einem Kalendertag höchstens
//     einen Lauf gibt.
//   - Wird der Dienst nach der Uhrzeit gestartet, entfällt der Lauf; der
//     nächste findet am Folgetag statt.

// maxDailyWait begrenzt einen einzelnen Warteabschnitt einer täglichen
// Auslöseschleife. Nach dem Aufwachen wird der Zielzeitpunkt neu berechnet.
// Dadurch wirken Zeitumstellung, Zonenwechsel und manuelle Uhrzeitänderungen
// auch mitten in einem langen Warteabschnitt; der Aufwand von einem Aufwachen
// pro Minute ist praktisch bedeutungslos.
const maxDailyWait = time.Minute

// nextDailyRun liefert den nächsten Ausführungszeitpunkt für die Uhrzeit
// hour:minute ab now. loc ist die Zone der Uhrzeit; nil bedeutet die lokale
// Systemzeit.
func nextDailyRun(now time.Time, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	year, month, day := local.Date()
	candidate := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if !candidate.After(now) {
		// time.Date normalisiert das Datum; +1 Tag ist auch am Monats- und
		// Jahresende korrekt.
		candidate = time.Date(year, month, day+1, hour, minute, 0, 0, loc)
	}
	return candidate
}

// dailyRunDate liefert den Kalendertag eines Ausführungszeitpunkts in der
// lokalen Zone. Er dient der Entdopplung bei der Zeitumstellung.
func dailyRunDate(at time.Time) string {
	return at.In(time.Local).Format("2006-01-02")
}

// runDailyTimer ist die Auslöseschleife eines täglichen Timers. Sie beendet
// sich wie die Intervall-Schleife über Dienstende oder Stop.
func (r *Runtime) runDailyTimer(entry *timerEntry, hour, minute int, stop <-chan struct{}) {
	defer r.wg.Done()
	lastRun := ""
	for {
		now := r.clock()
		next := r.nextDailyTarget(now, hour, minute)
		if dailyRunDate(next) == lastRun {
			next = r.nextDailyTarget(next.Add(time.Minute), hour, minute)
		}

		delay := next.Sub(now)
		if delay <= 0 {
			delay = time.Millisecond
		}
		if delay > maxDailyWait {
			delay = maxDailyWait
		}
		wait := time.NewTimer(delay)
		select {
		case <-r.ctx.Done():
			wait.Stop()
			return
		case <-stop:
			wait.Stop()
			return
		case <-wait.C:
		}
		if r.clock().Before(next) {
			continue // verkürzter Warteabschnitt
		}

		lastRun = dailyRunDate(next)
		if !entry.enabled.Load() || r.paused.Load() || r.stopping.Load() {
			// Beim geplanten Zeitpunkt nicht aktiv: Der Lauf entfällt, der
			// nächste findet am Folgetag statt.
			continue
		}
		r.fireTimer(entry, stop)
	}
}

// clock liefert die aktuelle Zeit; Tests können sie ersetzen.
func (r *Runtime) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// nextDailyTarget liefert den nächsten Ausführungszeitpunkt. Tests können die
// Berechnung über r.nextDaily verkürzen.
func (r *Runtime) nextDailyTarget(now time.Time, hour, minute int) time.Time {
	if r.nextDaily != nil {
		return r.nextDaily(now, hour, minute)
	}
	return nextDailyRun(now, hour, minute, time.Local)
}
