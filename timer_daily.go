package vbxd

import (
	"time"

	"vbxd/timercalendar"
)

// Kalendergesteuerte Timer.
//
// Tägliche, wöchentliche und monatliche Timer (auch am n-ten Wochentag im
// Monat) werden zur festgelegten lokalen Uhrzeit ausgelöst, unabhängig davon,
// wann der Dienst gestartet wurde. Maßgeblich ist die lokale Systemzeit des
// Servers.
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
//     nächste findet am Folgetag, in der Folgewoche beziehungsweise im
//     Folgemonat statt.
//   - Ein monatlicher Timer an einem Tag, den es in einem Monat nicht gibt
//     (z. B. der 31. im Februar), wird in diesem Monat nicht ausgelöst und
//     läuft erst wieder in einem Monat mit diesem Tag. Entsprechend
//     überspringt ein monatlicher Wochentags-Timer Monate ohne den n-ten
//     Wochentag (z. B. den 5. Freitag).

// maxCalendarWait begrenzt einen einzelnen Warteabschnitt einer
// kalendergesteuerten Auslöseschleife. Nach dem Aufwachen wird der Zielzeitpunkt
// neu berechnet. Dadurch wirken Zeitumstellung, Zonenwechsel und manuelle
// Uhrzeitänderungen auch mitten in einem langen Warteabschnitt; der Aufwand von
// einem Aufwachen pro Minute ist praktisch bedeutungslos.
const maxCalendarWait = time.Minute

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

// nextWeeklyRun liefert den nächsten Ausführungszeitpunkt für den Wochentag
// (1 = Montag bis 7 = Sonntag) und die Uhrzeit hour:minute ab now.
func nextWeeklyRun(now time.Time, weekday, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	// Go zählt Sonntag = 0 ... Samstag = 6; hier gilt Montag = 1 ... Sonntag = 7.
	target := weekday % 7
	daysAhead := (target - int(local.Weekday()) + 7) % 7
	year, month, day := local.Date()
	candidate := time.Date(year, month, day+daysAhead, hour, minute, 0, 0, loc)
	if !candidate.After(now) {
		candidate = time.Date(year, month, day+daysAhead+7, hour, minute, 0, 0, loc)
	}
	return candidate
}

// nextMonthlyRun liefert den nächsten Ausführungszeitpunkt für den Monatstag
// (1 bis 31) und die Uhrzeit hour:minute ab now. Monate, die den Tag nicht
// besitzen, werden übersprungen.
func nextMonthlyRun(now time.Time, day, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	year, month, _ := local.Date()
	for i := 0; i < 24; i++ {
		if day <= daysInMonth(year, month, loc) {
			candidate := time.Date(year, month, day, hour, minute, 0, 0, loc)
			if candidate.After(now) {
				return candidate
			}
		}
		month++
		if month > time.December {
			month = time.January
			year++
		}
	}
	// day liegt immer zwischen 1 und 31; spätestens nach 24 Monaten ist ein
	// gültiger Monat enthalten. Der Zweig dient nur der sicheren Rückgabe.
	return time.Date(year, month, day, hour, minute, 0, 0, loc)
}

// nextMonthlyWeekdayRun liefert den nächsten Ausführungszeitpunkt für den
// n-ten Wochentag im Monat ab now. nth > 0 zählt von vorn (1 = erster),
// nth < 0 von hinten (-1 = letzter). weekday gilt wie bei nextWeeklyRun als
// 1 = Montag bis 7 = Sonntag. Monate ohne diesen Termin werden übersprungen.
func nextMonthlyWeekdayRun(now time.Time, nth, weekday, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	year, month, _ := local.Date()
	for i := 0; i < 24; i++ {
		if day := monthlyWeekdayDay(year, month, nth, weekday, loc); day > 0 {
			candidate := time.Date(year, month, day, hour, minute, 0, 0, loc)
			if candidate.After(now) {
				return candidate
			}
		}
		month++
		if month > time.December {
			month = time.January
			year++
		}
	}
	// nth liegt immer im Bereich ±1 bis ±5; spätestens nach 24 Monaten ist ein
	// passender Monat enthalten. Der Zweig dient nur der sicheren Rückgabe.
	return time.Date(year, month, 1, hour, minute, 0, 0, loc)
}

// monthlyWeekdayDay liefert den Monatstag des n-ten Wochentags im angegebenen
// Monat oder 0, wenn es diesen Termin in dem Monat nicht gibt. Die Berechnung
// liegt zentral im Paket timercalendar, damit Zeitplan und Kalenderansicht
// dieselbe Terminlogik verwenden.
func monthlyWeekdayDay(year int, month time.Month, nth, weekday int, loc *time.Location) int {
	return timercalendar.MonthlyWeekdayDay(year, month, nth, weekday, loc)
}

// daysInMonth liefert die Anzahl der Kalendertage eines Monats in loc.
func daysInMonth(year int, month time.Month, loc *time.Location) int {
	return timercalendar.DaysInMonth(year, month, loc)
}

// calendarRunDate liefert den Kalendertag eines Ausführungszeitpunkts in der
// lokalen Zone. Er dient der Entdopplung bei der Zeitumstellung.
func calendarRunDate(at time.Time) string {
	return at.In(time.Local).Format("2006-01-02")
}

// runCalendarTimer ist die Auslöseschleife eines täglichen, wöchentlichen oder
// monatlichen Timers (auch mit Wochentag im Monat). Sie beendet sich wie die
// Intervall-Schleife über Dienstende oder Stop.
func (r *Runtime) runCalendarTimer(entry *timerEntry, schedule timerSchedule, stop <-chan struct{}) {
	defer r.wg.Done()
	lastRun := ""
	for {
		now := r.clock()
		next := r.nextCalendarTarget(schedule, now)
		if calendarRunDate(next) == lastRun {
			next = r.nextCalendarTarget(schedule, next.Add(time.Minute))
		}

		delay := next.Sub(now)
		if delay <= 0 {
			delay = time.Millisecond
		}
		if delay > maxCalendarWait {
			delay = maxCalendarWait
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

		lastRun = calendarRunDate(next)
		if !entry.enabled.Load() || r.paused.Load() || r.stopping.Load() {
			// Beim geplanten Zeitpunkt nicht aktiv: Der Lauf entfällt, der
			// nächste findet in der nächsten Periode statt.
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

// nextCalendarTarget liefert den nächsten Ausführungszeitpunkt für einen
// kalendergesteuerten Zeitplan. Tests können die Berechnung über die Haken
// nextDaily, nextWeekly, nextMonthly und nextMonthlyWeekday verkürzen.
func (r *Runtime) nextCalendarTarget(schedule timerSchedule, now time.Time) time.Time {
	switch schedule.kind {
	case timerScheduleDaily:
		if r.nextDaily != nil {
			return r.nextDaily(now, schedule.hour, schedule.minute)
		}
		return nextDailyRun(now, schedule.hour, schedule.minute, time.Local)
	case timerScheduleWeekly:
		if r.nextWeekly != nil {
			return r.nextWeekly(now, schedule.weekday, schedule.hour, schedule.minute)
		}
		return nextWeeklyRun(now, schedule.weekday, schedule.hour, schedule.minute, time.Local)
	case timerScheduleMonthly:
		if r.nextMonthly != nil {
			return r.nextMonthly(now, schedule.day, schedule.hour, schedule.minute)
		}
		return nextMonthlyRun(now, schedule.day, schedule.hour, schedule.minute, time.Local)
	case timerScheduleMonthlyWeekday:
		if r.nextMonthlyWeekday != nil {
			return r.nextMonthlyWeekday(now, schedule.nth, schedule.weekday, schedule.hour, schedule.minute)
		}
		return nextMonthlyWeekdayRun(now, schedule.nth, schedule.weekday, schedule.hour, schedule.minute, time.Local)
	default:
		return time.Time{}
	}
}
