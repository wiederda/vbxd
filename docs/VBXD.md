# VBXD

VBXD ist die Dienstruntime für VBX. Sie führt speziell für den Dienstbetrieb
erstellte `.vbb`-Programme als Windows-Dienst (Service Control Manager) oder
unter Linux als systemd-Dienst aus. Unter Linux ist zusätzlich der Betrieb als
Container möglich (Abschnitt 5.1).

Im Gegensatz zu VBXR übernimmt VBXD nicht nur die Ausführung eines Programms,
sondern auch dessen Einbindung in den Dienstlebenszyklus.

VBXD existiert ausschließlich als eine Variante (Full). Sie enthält sowohl die
Dienstintegration als auch die HTTP-API. Separate Varianten wie `vbxd-api`
oder `vbxd-service` gibt es nicht.

## 1. Aufgaben von VBXD

VBXD übernimmt:

- Ausführung von speziell für VBXD erstellten `.vbb`-Dateien
- Einbindung in den Windows Service Control Manager beziehungsweise systemd
- Verwaltung des Dienstlebenszyklus
- Aufruf der verpflichtenden Einstiegspunkte `OnStart` und `OnStop`
- Timer- und Ereignissteuerung
- HTTP-API für den Dienst
- Protokollierung in eine Logdatei mit optionaler Rotation und Windows-Ereignisprotokoll
- Schutz vor wiederholten Fehlstarts (Windows, Linux/systemd, Container)

## 2. Dienstprogramm und VBB-Dateien

Ein Dienstprogramm wird beim Kompilieren für den Dienstbetrieb gekennzeichnet.
Das geschieht automatisch, sobald das Programm `OnStart` und `OnStop`
definiert:

```text
vbxc build windows MeinDienst.vb -o MeinDienst.vbb
vbxc build linux   MeinDienst.vb -o MeinDienst.vbb
```

`-service` erzwingt den Dienstmodus ausdrücklich, `-interactive` erzwingt ein
interaktives Programm für VBXR. Ohne diese Angaben entscheidet VBXC anhand der
Lebenszyklusprozeduren: beide vorhanden → Dienst, keine vorhanden →
interaktiv. Ein Programm mit nur einer der beiden Prozeduren wird abgelehnt.

VBXD prüft vor der Ausführung:

1. ob die Datei im Modus `service` kompiliert wurde,
2. ob `OnStart` und `OnStop` vorhanden sind.

Eine interaktive `.vbb` wird von VBXD abgelehnt. Umgekehrt verweigert VBXR die
Ausführung einer Dienst-`.vbb`. Ältere Dateien ohne Modusangabe gelten als
interaktiv und müssen für den Dienstbetrieb neu gebaut werden.

Es wird keine separate Runtime-EXE für jedes einzelne Skript benötigt. VBXD ist
die gemeinsame Runtime für mehrere Dienstprogramme.

## 3. Dienstlebenszyklus

Ein VBXD-Programm muss die beiden Einstiegspunkte `OnStart` und `OnStop`
definieren. Beide sind verpflichtend; fehlt einer, wird das Programm nicht
ausgeführt und der Start gilt als fehlgeschlagen.

| Ereignis | Verpflichtung | Funktion |
|---|---|---|
| `OnStart` | Verpflichtend | Initialisierung und Start der programminternen Abläufe |
| `OnStop` | Verpflichtend | Kontrollierte Beendigung und Freigabe von Ressourcen |
| `OnShutdown` | Optional | Reaktion auf das Herunterfahren des Betriebssystems |
| `OnPause` | Optional | Reaktion auf das Pausieren des Dienstes |
| `OnContinue` | Optional | Reaktion auf das Fortsetzen des Dienstes |

Der Dienst meldet den Start erst als erfolgreich, wenn `OnStart` ohne Fehler
zurückgekehrt ist. Beim Beenden wird zuerst der gemeinsame HTTP-Listener
(API und gegebenenfalls Timer-Kalender) gestoppt, danach werden keine neuen
Timer mehr ausgelöst. Laufende Timer-Rückrufe werden bis zum verbleibenden
`shutdown_timeout` abgewartet. Erst danach folgen `OnShutdown` (nur beim
Systemshutdown) und `OnStop`. Alle Aufrufe sind durch `shutdown_timeout`
begrenzt.

### 3.1 Timer und Dienstisolation

Jede VBXD-Runtime besitzt ihre eigene Timerverwaltung mit eigenen
Auslöseschleifen. Da jeder Dienst als eigener Prozess läuft, können Timer
unterschiedlicher Dienste weder über gleiche Namen noch über gemeinsame
Zeitpläne kollidieren. Ein länger laufender Timer-Rückruf in einem Dienst
blockiert keine Timer anderer Dienste.

Auch innerhalb eines Dienstes laufen die Timer unabhängig voneinander. Jeder
Timer besitzt eine eigene Auslöseschleife, und jeder Rückruf läuft auf einer
eigenen Caller-VM mit eigenem Ausführungsstapel. Ein Mutex schützt den
gemeinsamen Interpreterzustand, wird aber an blockierenden Builtins (Datei-,
Netzwerk-, Datenbankzugriffe, `timer.Delay`) sowie periodisch während der
Ausführung freigegeben. Dadurch hält ein langer Rückruf die übrigen Timer
desselben Dienstes nicht an. Rückrufe desselben Timers laufen nie gleichzeitig;
ein noch laufender Rückruf verhindert die nächste Auslösung dieses Timers.
Das gilt auch für einen erneuten Start oder `timer.Restart`: Der Name ist je
Dienst eindeutig, und ein neuer Rückruf beginnt erst nach dem Ende des
vorigen.

Beim Stoppen werden laufende Rückrufe bis zum `shutdown_timeout` abgewartet,
bevor `OnShutdown`/`OnStop` laufen.

Timer-Namen werden ohne Beachtung der Groß-/Kleinschreibung verglichen. Bereits
beim Bauen prüft `vbxc build` im Service-Modus die Eindeutigkeit der Namen
sowie die Zuordnung zwischen `OnStart` und `OnStop`; ein Verstoß verhindert die
VBB-Datei. Das gilt für `timer.Start`, `timer.StartOnce`, `timer.StartDaily`,
`timer.StartWeekly`, `timer.StartMonthly` und
`timer.StartMonthlyWeekday`. Dynamische Timer-Namen werden abgelehnt, weil sie
sich nicht statisch prüfen lassen. Uhrzeiten, Wochentage, Monatstage und die
Nummer des Wochentags im Monat der kalendergesteuerten Timer müssen ebenfalls
Literale sein. `timer.StopAll()` in `OnStop` gilt als vollständige Bereinigung.

#### Timer-Arten

Alle Timer teilen sich dieselbe Verwaltung und Rückrufkonvention. Ein Name
bezeichnet innerhalb eines Dienstes genau einen Timer; ein erneuter Start
ersetzt Typ und Zeitplan.

##### Einmalige Timer

`timer.StartOnce(name, delayMs)` löst genau einmal nach der angegebenen
Verzögerung in Millisekunden aus:

```vb
Sub OnStart()
    timer.StartOnce("nachlauf", 600000)  ' in 10 Minuten
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_nachlauf()
    ' läuft genau einmal
End Sub
```

Nach der Auslösung ist der Timer deaktiviert, bleibt aber definiert und kann
mit `timer.Restart` erneut gestartet werden. `timer.Start(name, delayMs, True)`
ist gleichbedeutend.

##### Tägliche Timer

`timer.StartDaily(name, "HH:MM")` löst jeden Tag zur angegebenen lokalen
Uhrzeit aus:

```vb
Sub OnStart()
    timer.StartDaily("backup", "06:00")
    timer.StartDaily("report", "23:45")
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_backup()
    ' läuft jeden Tag um 06:00 lokaler Serverzeit
End Sub
```

- Uhrzeit im 24-Stunden-Format (`"6:00"` ist ebenfalls zulässig); maßgeblich ist
  die lokale Systemzeit des Servers, Stunden 0-23 und Minuten 0-59.
- Die Auslösung ist unabhängig vom Startzeitpunkt: Ein Start vor 06:00 führt zum
  Lauf um 06:00; ein Start um 07:00 führt am selben Tag zu keinem Lauf, der
  nächste findet am Folgetag statt.
- Mehrere tägliche Timer pro Dienst sind möglich und unabhängig. Namen werden
  wie bei Intervall-Timern ohne Beachtung der Groß-/Kleinschreibung verglichen
  und beim Bauen auf Eindeutigkeit geprüft.
- Ein Name kann nicht gleichzeitig mehrere Timer-Arten bezeichnen; ein erneuter
  Start ersetzt Typ und Zeitplan. `timer.Daily(name)` liefert die Uhrzeit,
  `timer.Interval`/`timer.SetInterval` gelten nur für Intervall-Timer.
- Zeitumstellung: Maßgeblich bleibt die lokale Uhrzeit. Existiert sie beim
  Vorstellen der Uhr nicht (z. B. 02:30), wird der Timer einmal zum
  nächstmöglichen Zeitpunkt danach ausgelöst. Beim Zurückstellen wird genau
  einer der beiden Zeitpunkte verwendet; pro Kalendertag gibt es höchstens
  einen Lauf, auch wenn die Uhr zwischen zwei Auslösungen zurückgestellt wird.

##### Wöchentliche Timer

`timer.StartWeekly(name, weekday, "HH:MM")` löst wöchentlich am angegebenen
Wochentag zur lokalen Uhrzeit aus:

```vb
Sub OnStart()
    timer.StartWeekly("wochenbericht", "Montag", "08:00")
    timer.StartWeekly("pruefung", 5, "18:30")  ' 5 = Freitag
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_wochenbericht()
    ' läuft jeden Montag um 08:00 lokaler Serverzeit
End Sub
```

- `weekday` ist entweder eine Zahl von 1 (Montag) bis 7 (Sonntag) oder ein
  Wochentagsname. Deutsche und englische Namen sowie übliche Abkürzungen werden
  ohne Beachtung der Groß-/Kleinschreibung akzeptiert.
- Ein Start nach dem Termin führt am selben Tag zu keinem Lauf; der nächste
  findet in der Folgewoche statt.
- Zeitumstellung und Entdopplung entsprechen den täglichen Timern.

##### Monatliche Timer

`timer.StartMonthly(name, day, "HH:MM")` löst monatlich am angegebenen
Monatstag zur lokalen Uhrzeit aus:

```vb
Sub OnStart()
    timer.StartMonthly("monatsbericht", 1, "06:00")
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_monatsbericht()
    ' läuft am 1. jedes Monats um 06:00 lokaler Serverzeit
End Sub
```

- `day` ist eine Zahl von 1 bis 31.
- Existiert der Tag in einem Monat nicht (z. B. der 31. im Februar), entfällt der
  Lauf für diesen Monat; der nächste Lauf findet in einem Monat mit diesem Tag
  statt.
- Ein Start nach dem Termin führt im laufenden Monat zu keinem Lauf; der nächste
  findet im Folgemonat statt. Zeitumstellung und Entdopplung entsprechen den
  täglichen Timern.

##### Monatliche Wochentags-Timer

`timer.StartMonthlyWeekday(name, nth, weekday, "HH:MM")` löst monatlich am
n-ten Wochentag zur lokalen Uhrzeit aus:

```vb
Sub OnStart()
    timer.StartMonthlyWeekday("invoice", 1, "Sunday", "08:00")   ' 1. Sonntag
    timer.StartMonthlyWeekday("maintenance", 2, "Saturday", "02:00") ' 2. Samstag
    timer.StartMonthlyWeekday("cleanup", -1, "Friday", "22:00")  ' letzter Freitag
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_invoice()
    ' läuft am ersten Sonntag jedes Monats um 08:00 lokaler Serverzeit
End Sub
```

- `nth` ist eine ganze Zahl von 1 bis 5 (n-ter Wochentag von vorn) oder von -1
  bis -5 (n-ter Wochentag von hinten; -1 ist der letzte). `0` ist ungültig.
- `weekday` akzeptiert wie bei `timer.StartWeekly` die Zahlen 1 (Montag) bis 7
  (Sonntag) sowie deutsche und englische Wochentagsnamen und Abkürzungen.
- Existiert der Termin in einem Monat nicht (z. B. der 5. Freitag), entfällt der
  Lauf für diesen Monat; der nächste Lauf findet in einem passenden Monat statt.
- Ein Start nach dem Termin führt im laufenden Monat zu keinem Lauf; der nächste
  findet im Folgemonat statt. Zeitumstellung und Entdopplung entsprechen den
  täglichen Timern.

Beim Dienststopp werden wartende Timer über `timer.Stop`, `timer.StopAll` oder
das Dienstende beendet; laufende Rückrufe unterliegen wie bisher
`timers.max_concurrent`.

Die Abnahmekriterien aus der Timer-Anforderung prüft
`vbxd/timer_services_test.go`: zwei Dienste mit gleichem Timernamen, ein
blockierender Handler in einem anderen Dienst, ein langer Handler neben einem
weiteren Timer desselben Dienstes, ein Dienstneustart sowie das Stoppen während
eines laufenden Handlers. `vbxd/timer_isolation_test.go` prüft zusätzlich, dass
Rückrufe desselben Namens auch nach einem erneuten Start nicht überlappen und
dass `timers.max_concurrent` wirkt. `vbxd/timer_daily_test.go` deckt die
tägliche Ausführung ab: Zeitplanlogik inklusive Sommer-/Winterzeit,
Auslösung genau einmal, Unabhängigkeit zweier täglicher Timer, ungestörte
Intervall-Timer und sauberes Beenden. `vbxd/timer_calendar_test.go` prüft
einmalige, wöchentliche, monatliche und monatliche Wochentags-Timer
einschließlich Monatswechsel, übersprungener Monatstage und -wochentage,
Zeitumstellung, Laufzeit-API und End-to-End-Auslösung.

Die geplanten Ausführungstage aller Timer-Arten für die Kalenderansicht
berechnet das Paket `vbxd/timercalendar` aus einer lesenden Momentaufnahme der
bestehenden Timerverwaltung. Das Paket `vbxd/api` stellt sie unter `GET /timer`
dar (Abschnitt 7). `vbxd/timercalendar/timercalendar_test.go` und
`vbxd/api/timer_test.go` prüfen unter anderem die Berechnung für alle
Timer-Arten, Monats- und Jahreswechsel, nicht existierende Monatstage und
Wochentagspositionen, mehrere Timer am selben Tag, die Farbzuordnung, die
Tagesdetails, die Zeiträume 3/6/9 Monate und `Alle`, vergangene und künftige
Jahre, die Navigation über Jahresgrenzen, die responsive Darstellung, die
Sicherheitsregeln sowie die Trennung der Timer verschiedener Dienste.

## 4. Konfiguration

Die Dienstkonfiguration liegt in einer externen JSON-Datei. Relative Pfade für
`program` und `log.file` werden relativ zum Verzeichnis der JSON-Datei
aufgelöst. Die JSON-Datei wird bei der Installation weder kopiert noch
verändert.

```json
{
  "name": "DemoDienst",
  "display_name": "VBXD Demo-Dienst",
  "description": "Beispieldienst mit Timer und HTTP-API",

  "program": "DemoDienst.vbb",

  "shutdown_timeout": 10000,

  "service": {
    "start_type": "automatic",
    "account": "LocalSystem"
  },

  "log": {
    "level": "info",
    "file": "logs/DemoDienst.log",
    "rotation": {
      "type": "size",
      "max_file_size": 10485760,
      "max_files": 10
    }
  },

  "http": {
    "bind": "127.0.0.1:49180"
  },

  "calendar": {
    "enabled": true
  },

  "api": {
    "enabled": true,
    "authentication": {
      "enabled": true,
      "type": "bearer",
      "sec": true,
      "api_key": "HKCU\\Software\\VBX\\Services\\DemoDienst\\ApiKey"
    }
  },

  "system_services": {
    "allowed": {
      "W3SVC": ["start", "stop", "restart"],
      "SomeService": ["start"]
    }
  }
}
```

| Feld | Bedeutung |
|---|---|
| `name` | Technischer Dienstname |
| `display_name` | Anzeigename des Dienstes |
| `description` | Dienstbeschreibung |
| `program` | Pfad zur auszuführenden `.vbb`-Datei |
| `shutdown_timeout` | Maximale Beendigungszeit in Millisekunden |
| `service` | Installationsvorgaben für den Betriebssystemdienst |
| `log` | Protokollierung |
| `http` | Gemeinsamer HTTP-Listener für API und Timer-Kalender (Abschnitt 4.5) |
| `calendar` | Timer-Kalender, unabhängig von der API aktivierbar (Abschnitt 4.5) |
| `api` | Programmatische HTTP-API |
| `system_services` | Freigaben für die Steuerung externer Betriebssystemdienste (Abschnitt 4.3) |

Reguläre Logausgaben erfolgen ausschließlich in `log.file`. Konsole und
Windows-Ereignisprotokoll sind nicht konfigurierbar: Eine Konsolenausgabe gibt
es nicht, und das Ereignisprotokoll erhält unter Windows ausschließlich die in
Abschnitt 9.2 genannten Fehlerereignisse. `log.rotation` aktiviert optional die
Größen- oder Tagesrotation (Abschnitt 4.4).

### 4.1 Installationsvorgaben

`service.start_type` (`automatic`, `manual`, `disabled`) und `service.account`
gelten ausschließlich bei der erstmaligen Installation. Danach sind die
Einstellungen in der Windows-Dienstverwaltung maßgeblich. Ein Passwort wird nie
in der JSON gespeichert; es wird ausschließlich über die Windows-
Dienstverwaltung hinterlegt.

### 4.2 Umgebungsvariablen

VBXD wertet folgende Umgebungsvariablen aus (die ersten drei wie VBXR):

| Variable | Wirkung |
|---|---|
| `VBX_FFMPEG` | Pfad zur auszuführenden FFmpeg-Binary. Ohne Angabe wird `ffmpeg` über `PATH` gesucht. |
| `VBX_PLUGIN_PATH` | Verzeichnis der WASM-Plugins. Ohne Angabe `plugins/` neben der VBXD-Binary. |
| `VBX_PLUGIN_CACHE` | Verzeichnis für den Plugin-Cache. Ohne Angabe das Benutzer-Cache-Verzeichnis. |
| `VBX_SIGN_DIR` | Verzeichnis mit dem öffentlichen Signaturschlüssel `id_sig.pub`. Ohne Angabe das Verzeichnis der VBXD-Binary. Wird bei `service install` in die Dienstumgebung übernommen. |

Zusätzlich wertet VBXD folgende Variablen aus (insbesondere im Container):

| Variable | Wirkung |
|---|---|
| `VBXD_HOME` | Datenverzeichnis für Konfigurationssuche und Standard-Logpfad. Ohne Angabe `%ProgramData%\vbxd`, `$XDG_CONFIG_HOME/vbxd` beziehungsweise `$HOME/.config/vbxd`. |
| `VBXD_CONTAINER` | Mit `1` aktiviert der Aufruf ohne Argumente den Containerstart (nur Linux). |
| `VBXD_CONFIG` | Pfad zur Dienstkonfiguration im Containerbetrieb (z. B. `/etc/vbxd/vbxd.json`). |

**Wichtig für den Dienstbetrieb:**

Die Umgebungsvariablen müssen systemweit (global) als Systemumgebungsvariablen eingerichtet sein, sofern sie im Dienstbetrieb benötigt werden.

Benutzerbezogene Umgebungsvariablen reichen nicht aus, da Windows- und Linux-Dienste häufig unter einem anderen Dienstkonto als dem Benutzerkonto des Administrators ausgeführt werden.

Änderungen an den Systemumgebungsvariablen werden erst nach einem Neustart des Dienstes wirksam.

### 4.3 Zugriffskontrolle für Betriebssystemdienste

`system_services.allowed` legt verbindlich fest, welche externen
Betriebssystemdienste eine VBB starten, stoppen oder neu starten darf. Die
Freigaben stammen ausschließlich aus der JSON-Datei; die VBB kann sie weder
setzen noch erweitern.

```json
"system_services": {
  "allowed": {
    "W3SVC": ["start", "stop", "restart"],
    "SomeService": ["start"],
    "AnotherService": ["stop", "restart"]
  }
}
```

- Der Schlüssel ist der Dienstname des Betriebssystems: unter Windows der
  Windows-Dienstname, unter Linux der systemd-Unit-Name.
- Erlaubt sind `start`, `stop` und `restart`. `restart` muss ausdrücklich
  genannt werden; `start` und `stop` schließen ihn nicht ein.
- Dienstnamen und Aktionen werden ohne Beachtung der Groß-/Kleinschreibung
  verglichen.
- Jede Aktion wird zentral in VBXD geprüft, unabhängig davon, ob
  `service.Start`, `service.Stop` oder `service.Restart` direkt aus der VBB
  oder über einen HTTP-Handler aufgerufen wird. Eine ausgetauschte VBB erhält
  dadurch keine zusätzlichen Rechte.
- Fehlt `system_services`, ist die Dienststeuerung vollständig gesperrt. Fehlt
  `allowed` innerhalb eines vorhandenen Blocks, verweigert VBXD den Start. Eine
  leere `allowed`-Liste erlaubt nichts; eine leere Aktionsliste bei einem
  aufgeführten Dienst ebenfalls nicht.
- Unbekannte Aktionen, leere Dienstnamen, Zeilenumbrüche und doppelte
  Dienstnamen (ohne Beachtung der Groß-/Kleinschreibung) sind
  Konfigurationsfehler.
- Verweigerte Aktionen werden als Warnung protokolliert, Ausführungsfehler
  (fehlende Rechte, unbekannter Dienst, ungünstiger Dienstzustand) als Fehler.
- Die frühere Konfiguration `api.permissions.services` wird nicht mehr
  ausgewertet. Enthält sie Einträge, verweigert VBXD den Start mit einem
  Hinweis auf `system_services.allowed`; die Nullwerte (`enabled: false`,
  leere Listen) bleiben zulässig.
- `service.SetStartType`, `service.Install` und `service.Delete` sind nicht
  Teil dieses Berechtigungsmodells; dafür gelten weiterhin die Rechte des
  Dienstkontos. Gleiches gilt für die Ausführung beliebiger Programme über
  `proc.*`.

### 4.4 Logrotation und Archivdateien

Die Rotation ist optional. Es ist immer höchstens ein Verfahren aktiv; ohne
`log.rotation` findet keine automatische Rotation statt.

Größenrotation:

```json
"log": {
  "level": "info",
  "file": "logs/ApiDemo.log",
  "rotation": {
    "type": "size",
    "max_file_size": "10MiB",
    "max_files": 5
  }
}
```

Alternativ ist die bisherige numerische Angabe in Bytes weiterhin gültig
(`"max_file_size": 10485760`).

Tagesrotation:

```json
"log": {
  "level": "info",
  "file": "logs/ApiDemo.log",
  "rotation": {
    "type": "daily",
    "max_files": 5
  }
}
```

- `size` rotiert, sobald die aktive Datei `max_file_size` Byte überschreiten
  würde. `max_file_size` ist bei `size` Pflicht und kann als Byte-Zahl oder als
  natürliche Größenangabe angegeben werden:

  | Einheit | Faktor in Bytes |
  |---|---:|
  | `KB` | 1.000 |
  | `MB` | 1.000.000 |
  | `GB` | 1.000.000.000 |
  | `KiB` | 1.024 |
  | `MiB` | 1.048.576 |
  | `GiB` | 1.073.741.824 |

  Groß-/Kleinschreibung wird ignoriert, Leerzeichen zwischen Zahl und Einheit
  sowie Dezimalwerte (z. B. `1.5MB`) sind erlaubt. Zahlen ohne Einheit werden
  nur als numerischer JSON-Wert in Bytes interpretiert; Zeichenketten ohne
  gültige Einheit, `0`, negative Werte und Überläufe sind ungültig. Fehler
  nennen den Konfigurationspfad und den ungültigen Wert
  (z. B. `log.rotation.max_file_size: ungültige Größenangabe "10XB"`). Die
  Umrechnung liegt zentral in `vbxd/configsize`; intern wird ausschließlich mit
  Bytes gearbeitet.
- `daily` rotiert täglich um 00:00 Uhr lokaler Systemzeit, auch wenn in der
  Zwischenzeit keine Logeinträge geschrieben wurden. `max_file_size` ist bei
  `daily` nicht zulässig; beide Verfahren lassen sich nicht kombinieren. Eine
  leere aktive Datei wird nicht als leeres Archiv abgelegt; der Tageswechsel
  wird lediglich vermerkt.
- `max_files` begrenzt die Anzahl archivierter Dateien; fehlt der Wert, gelten
  5. Bei Überschreitung werden die ältesten Archive gelöscht. Die aktive
  Logdatei wird nie durch die Aufbewahrungsregel entfernt.
- Unbekannte Typen, fehlende Größenangaben und negative Werte verhindern den
  Start mit einer verständlichen Meldung.
- Die aktive Datei behält ihren Namen. Archivierte Dateien erhalten einen
  Zeitstempel und die verbindliche Endung `.log.bak`:

  ```text
  logs/
    ApiDemo.log
    ApiDemo_20261214_000000.log.bak
    ApiDemo_20261214_143522.log.bak
  ```

  Das Muster `Name_YYYYMMDD_HHMMSS.log.bak` ist chronologisch sortierbar und
  über `*.log.bak` gezielt auffindbar. Mehrere Rotationen in derselben Sekunde
  erhalten einen zusätzlichen Zähler vor der Endung; die aktive Datei bleibt
  unverändert.
- Fehler bei Rotation, Umbenennung oder Bereinigung werden als Fehlerzeile in
  die aktive Logdatei geschrieben. Dieselbe Störung wird nicht wiederholt
  gemeldet, damit keine Endlosschleife entsteht.

Die früheren Felder `log.console`, `log.eventlog`, `log.max_file_size`,
`log.max_files` und `log.max_size_mb` werden nicht mehr ausgewertet. Bestehende
Konfigurationen müssen auf den Block `log.rotation` umgestellt werden; ohne
diesen Block findet keine Rotation statt.

### 4.5 Gemeinsamer HTTP-Listener und Timer-Kalender

VBXD betreibt höchstens einen HTTP-Listener je Runtime. Er wird über `http.bind`
an eine Adresse `host:port` gebunden; Standard ist `127.0.0.1:49180`. Für ältere
Konfigurationen wird ein gesetztes `api.bind` beim Laden als gemeinsame
Bind-Adresse übernommen, sofern `http.bind` nicht ausdrücklich angegeben ist.
Beim Speichern wird ausschließlich `http.bind` geschrieben.

Der Listener wird nur gestartet, wenn mindestens eine HTTP-Funktion aktiviert
ist. `calendar.enabled` aktiviert den Timer-Kalender unabhängig von
`api.enabled`; die VBB muss dafür nicht `api.Start()` aufrufen. Bei aktiviertem
Kalender startet VBXD den gemeinsamen Listener nach erfolgreichem `OnStart`
automatisch. `api.enabled` allein öffnet noch keinen Port: Die API-Routen
werden erst durch `api.Start()` freigegeben.

| `calendar.enabled` | `api.enabled` | Verhalten |
|---|---|---|
| `false` | `false` | Kein HTTP-Listener; keine HTTP-Routen |
| `true` | `false` | Nur Timer-Kalender unter `GET /timer`, ohne `api.Start()` |
| `false` | `true` | Nur API, sofern die VBB `api.Start()` aufruft |
| `true` | `true` | Timer-Kalender und API auf demselben Listener |

- `GET /timer` ist ausschließlich lesend erreichbar (`GET`, `HEAD` über die
  GET-Route) und liefert die eingebettete Kalenderansicht. Nicht aktivierte
  Funktionen bleiben unsichtbar: Bei deaktiviertem Kalender liefert `/timer`
  `404`; solange die API nicht über `api.Start()` freigegeben ist, liefern
  API-Routen, `/health` und der API Explorer `404`.
- `api.Start()` aktiviert die API-Routen auf dem gemeinsamen Listener. Läuft
  der Listener bereits für den Timer-Kalender, wird dieselbe Instanz genutzt
  und kein zweiter Listener geöffnet. `api.Stop()` nimmt nur die API-Routen
  zurück; der Listener bleibt bestehen, solange `calendar.enabled` aktiv ist.
  Erst das Beenden des Dienstes schließt den Listener.
- Der Timer-Kalender übernimmt die API-Authentifizierung nicht: Ein API-Token
  ist weder erforderlich noch schädlich, und `api.permissions.read` gilt nicht
  für `/timer`. Die optionale Transportprüfung `OnAccess(ip)` gilt dagegen für
  den gesamten Listener und damit auch für den Kalender.
- Weil `/timer` nicht an die API-Authentifizierung gebunden ist, darf ein
  aktivierter Kalender ausschließlich an eine Loopback-Adresse (`localhost`,
  `127.0.0.1` oder `::1`) binden; andere Bind-Adressen werden beim Start
  abgelehnt. Für Zugriffe aus dem Netzwerk ist ein vorgeschalteter
  zugriffsgeschützter Reverse Proxy erforderlich. Eine aktivierte API ohne
  Authentifizierung unterliegt derselben Loopback-Einschränkung; mit
  `api.authentication.enabled` oder dem Legacy-Schlüssel `api.api_key` darf
  die API auch an eine andere Adresse binden, sofern der Kalender deaktiviert
  ist.
- Der Kalender und seine Ressourcen werden vollständig aus der Runtime
  gelesen; es gibt keine zweite Timerverwaltung und keine externen
  Abhängigkeiten. Einzelheiten zu Darstellung, Zeiträumen und Schutzregeln
  stehen in Abschnitt 7.

## 5. Kommandozeile

```text
vbxd service install <konfiguration.json> [--exe <pfad>]
vbxd service uninstall <name> [--purge]
vbxd service eventlog
vbxd apikey approve <konfiguration.json>
vbxd apikey status <konfiguration.json>
vbxd token
```

Im Container (Linux) startet VBXD ohne Kommandozeilenargumente, wenn
`VBXD_CONTAINER=1` gesetzt ist; der Konfigurationspfad wird dann aus
`VBXD_CONFIG` gelesen (Abschnitt 5.1).

Die öffentliche CLI dient der Installation und Deinstallation sowie der
Token-Erzeugung. Die laufende Dienststeuerung erfolgt ausschließlich über das
Betriebssystem:

| Aufgabe | Windows | Linux |
|---|---|---|
| Starten | `sc.exe start <name>` | `systemctl start vbxd-<name>.service` |
| Stoppen | `sc.exe stop <name>` | `systemctl stop vbxd-<name>.service` |
| Status | `sc.exe query <name>` | `systemctl status vbxd-<name>.service` |
| Pause/Fortsetzen | `sc.exe pause|continue <name>` | nicht unterstützt |

`vbxd run`, der direkte Start einer `.vbb` und `vbxd service run` sind
entfallen. Im klassischen Dienstbetrieb wird VBXD ausschließlich durch den
Betriebssystem-Dienstmanager gestartet (Windows SCM, Linux systemd); der dafür
verwendete interne Dienstmodus ist kein Benutzerbefehl. Im Container startet
VBXD ohne Argumente über `VBXD_CONTAINER=1` (Abschnitt 5.1).

`vbxd service install` übernimmt Starttyp und Dienstkonto aus der JSON und
hinterlegt den vollständigen Pfad der JSON-Datei in der Dienstkommandozeile.
Damit findet Windows die Konfiguration unabhängig vom Arbeitsverzeichnis.

Unter Linux schreibt `service install` eine systemd-Unit mit
`Restart=on-failure`, `RestartSec=5` und `StartLimitIntervalSec=0`; die
Fehlstartbegrenzung führt VBXD selbst (Abschnitt 8.2). `pause`/`continue`
werden von systemd nicht unterstützt.

Unter Windows wird der Dienst bei `service uninstall` wie bei `sc delete`
zunächst gestoppt, dann mit `DELETE`-Recht geöffnet und über `DeleteService`
entfernt. Eigene Dienst- und Dienstmanager-Handles werden vor der
Erfolgsmeldung geschlossen; anschließend prüft VBXD, bis der Dienst nicht mehr
im Dienstmanager vorhanden ist. Windows entfernt einen Dienst erst, nachdem
alle offenen Handles geschlossen sind. Hält ein anderes Programm (z. B. eine
geöffnete Dienste-Konsole) noch ein Handle, bleibt der Dienst vorübergehend
zum Löschen markiert; VBXD meldet diesen Zustand als Fehler statt als Erfolg.

### 5.1 Betrieb im Container (Linux)

VBXD lässt sich als Linux/amd64-Container betreiben. Die Container-Laufzeit
übernimmt dabei die Rolle des Dienstmanagers; systemd und
`vbxd service install` sind nicht erforderlich. Der Container startet VBXD
ohne Kommandozeilenargumente über `VBXD_CONTAINER=1`; der Konfigurationspfad
kommt aus `VBXD_CONFIG`.

Im Repository liegen dafür:

| Datei | Zweck |
|---|---|
| `Dockerfile.vbxd` | Multi-Stage-Image, unprivilegierter Benutzer 10001 |
| `compose.vbxd.yaml` | Beispiel für Ports, Volumes, Healthcheck und Sicherheit |
| `deploy/vbxd/` | Beispielkonfiguration, Dienstprogramm und Anleitung |

Das Dockerfile setzt `VBXD_CONTAINER=1`, `VBXD_CONFIG=/etc/vbxd/vbxd.json` und
`VBXD_HOME=/var/lib/vbxd`. Die vorhandene Konfigurationsdatei (`vbxd.json` im
Beispiel) bleibt die einzige Konfigurationsquelle; es gibt keine
Docker-spezifische Parallelstruktur.

```bash
docker compose -f compose.vbxd.yaml up -d --build
```

Verzeichnisse im Container:

```text
/app                 vbxd-Binary
/etc/vbxd            vbxd.json und .vbb (read-only)
/var/lib/vbxd        persistente Anwendungsdaten
/var/log/vbxd        optionale Datei-Logs
/run/secrets         API-Schlüsseldatei bei authentication.sec=false (read-only)
```

Voraussetzungen und Grenzen:

- **Nur `linux/amd64`.** Die `.vbb` ist an Ziel-OS und Architektur gebunden
  (`vbxc build linux ...`). Auf `linux/arm64` lässt sie sich ohne Emulation
  nicht laden; der JIT existiert nur für amd64.
- **Kein `service install`.** Es verlangt root, schreibt eine systemd-Unit und
  ruft `systemctl` auf. Im Container wird VBXD stattdessen direkt über
  `VBXD_CONTAINER=1` gestartet.
- **Keine Windows-Container.** Der Windows-Startpfad verlangt den
  Dienstmanager (SCM).
- **Ausführbarer Speicher.** Der JIT belegt Code über `mmap` und
  `mprotect(PROT_EXEC)`. Das Standard-seccomp-Profil von Docker erlaubt das;
  restriktive Profile müssen es zulassen. Für `.vbb` gibt es keinen
  Interpreter-Rückfall. `seccomp=unconfined` ist nicht erforderlich.
- **Datei-Log.** Reguläre Meldungen gehen ausschließlich in `log.file`. Eine
  Konsolenausgabe gibt es auch im Container nicht; `docker logs` enthält daher
  keine fachlichen Meldungen. Für die Auswertung `log.file` auf
  `/var/log/vbxd/...` im beschreibbaren Named Volume setzen.
- **API erreichbar machen.** Für Zugriff aus anderen Containern oder über die
  Portweiterleitung `http.bind` auf `0.0.0.0:<port>` setzen und die
  Authentifizierung aktivieren. `api.authentication.sec=true` ist nur unter
  Windows verfügbar; im Container `sec=false` mit Schlüsseldatei (z. B.
  Docker-Volume oder Secret) verwenden. Der Timer-Kalender darf wegen seiner
  getrennten Zugriffsregeln nicht an eine Nicht-Loopback-Adresse binden; ist
  `calendar.enabled` gesetzt, muss `http.bind` auf einer Loopback-Adresse
  bleiben oder der Kalender deaktiviert werden.
- **Health-Endpunkt.** `GET /health` ist als interne Systemroute in die API
  eingebaut und liefert JSON mit `status`, `service`, `started` und `uptime`.
  Er unterliegt denselben Sicherheitsregeln wie die übrigen API-Routen
  (Bearer-Authentifizierung, `OnAccess`, `api.permissions.read`); der
  Compose-Healthcheck sendet daher den API-Schlüssel mit. Das Dienstprogramm
  muss `api.Start()` aufrufen; `api.enabled` allein gibt die API-Routen nicht
  frei. Ein laufender Listener für den Timer-Kalender ersetzt diesen Aufruf
  nicht. Eine eigene VBB-Route kann `/health` gezielt überschreiben
  (`api.Route("GET", "/health", ...)`).
- **API Explorer.** `GET /` liefert automatisch eine HTML-Übersichtsseite mit
  allen registrierten Endpunkten aus dem zentralen Routenregister und einem
  interaktiven Testclient. Die Explorer-Route `GET /` selbst wird nicht in der
  Endpunktübersicht aufgeführt und ist exklusiv dem API Explorer vorbehalten;
  eine VBB-Registrierung des Pfads `/` wird unabhängig von der Methode
  abgelehnt. Die Oberfläche orientiert sich an den FastAPI-Docs
  (Swagger UI): einspaltige, nach Herkunft gruppierte, aufklappbare
  Operationskarten mit methodenfarbigen Zeilen und dem Testclient direkt am
  jeweiligen Endpunkt. Die Einträge sind nach Methode und Pfad
  filterbar; der Testclient führt Requests erst nach `Try it out` und `Execute`
  aus. Über `Authorize` lässt sich ein Bearer-Token global für geschützte
  Endpunkte setzen; ein Token direkt am Endpunkt überschreibt diese Vorgabe.
  Tokens bleiben nur im Arbeitsspeicher der Seite. Der Explorer gehört fest zur
  aktivierten API und wird ausschließlich über `api.enabled` zusammen mit
  `api.Start()` eingeschaltet; eine eigene Explorer-Konfiguration gibt es
  nicht. Die Timer-Kalenderroute erscheint in der Explorer-Übersicht nur, wenn
  `calendar.enabled` gesetzt ist.
- **Geordnetes Beenden.** `docker stop` sendet SIGTERM und wird verarbeitet.
  `stop_grace_period` in Compose ist größer als `shutdown_timeout`
  (`35s` gegenüber `10s` im Beispiel).
- **Persistenz.** `vbxd_data` und `vbxd_logs` sind Named Volumes. Sie bleiben
  bei `docker compose down` erhalten und funktionieren mit dem
  unprivilegierten Benutzer, weil Docker die Eigentümerschaft aus dem Image
  übernimmt. Im Volume `vbxd_data` liegt auch der persistente Fehlstartzähler
  unter `/var/lib/vbxd/state/failstarts/` (Abschnitt 8.3).
- **Keine systemd-Abfragen.** `service.List` und `service.Status` benötigen
  systemd und sind im Container ohne systemd nicht nutzbar.
- **Schreibrechte.** Das Root-Dateisystem ist read-only; `/tmp` ist ein
  tmpfs. Schreibpfade sind auf die eingebundenen Volumes beschränkt.

## 6. Dienstkonto und geschützte Schlüsselablage

Die Sicherheit der API-Schlüsselverwaltung hängt von der tatsächlichen
Windows-Prozessidentität ab. Die Angabe `service.account` in der JSON ist nur
eine Installationsvorgabe und kein Nachweis für die laufende Identität.

Bei `api.authentication.sec: true` wird der Schlüssel mit Windows DPAPI im
Modus `CurrentUser` verschlüsselt. `LocalSystem`, `LocalService` und
`NetworkService` sind dafür nicht zulässig:

| Kontoart | Installation | Initialisierung und Dauerbetrieb bei `sec: true` |
|---|---|---|
| Lokales Benutzerkonto | Zulässig | Zulässig |
| Domänenbenutzerkonto | Zulässig | Zulässig |
| LocalSystem / LocalService / NetworkService | Zulässig | Nicht zulässig |

gMSA-Konten werden derzeit nicht unterstützt.

### 6.1 Ablauf der Initialisierung

1. Dienst mit `vbxd service install <konfiguration.json>` anlegen.
2. Dienstkonto bei Bedarf in der Windows-Dienstverwaltung ändern.
3. Initialisierung ausdrücklich freigeben:

   ```text
   vbxd apikey approve <konfiguration.json>
   ```

4. Klartextschlüssel in die Übergabedatei legen. Ohne eigene Angabe ist das
   `api-key.txt` im Verzeichnis der JSON-Datei; über
   `api.authentication.handover_file` lässt sich ein anderer Pfad setzen.
   Ein geeigneter Schlüssel lässt sich mit `vbxd token` erzeugen.
5. Dienst starten. VBXD prüft Prozess-SID und Dienstkonto, verschlüsselt den
   Schlüssel, prüft die Entschlüsselung und setzt den Status auf `Completed`.
   Die Übergabedatei wird anschließend gelöscht.

Die Freigabe ist einmalig. Ein normaler Dienststart löst die Verschlüsselung
nie selbst aus. Nach einem Fehler bleibt der Status `Pending`, die
Übergabedatei bleibt erhalten und ein Administrator muss erneut freigeben.

Der Status lässt sich ohne Preisgabe des Schlüssels abfragen:

```text
vbxd apikey status <konfiguration.json>
```

Nach einem Kontowechsel stimmt die gespeicherte SID nicht mehr mit der
Prozess-SID überein. VBXD verweigert dann den Start, ohne den Schlüssel
automatisch neu zu verschlüsseln.

Bei `sec: false` wird der Schlüssel aus der unter `api_key` angegebenen Datei
gelesen. Diese Variante bietet nicht denselben Schutz wie DPAPI.

## 7. API-Zugriffsschutz

VBXD stellt zwei unabhängig voneinander aktivierbare HTTP-Funktionen bereit,
die sich denselben HTTP-Listener teilen: die programmatische API
(`api.enabled`, Aktivierung der Routen durch `api.Start()`) und den
Timer-Kalender (`calendar.enabled`). Bei deaktivierter API öffnet VBXD für
sie keine API-Routen, kein `/health` und keinen Explorer; der Timer-Kalender
ist davon unabhängig. Bei deaktiviertem Kalender bleibt `/timer` mit `404`
verborgen. Ist mindestens eine Funktion aktiviert, lauscht VBXD an
`http.bind`; jede Funktion liefert ausschließlich ihre eigenen Routen aus.
Die vollständige Aktivierungsmatrix steht in Abschnitt 4.5.

- Standard-Bind ist `127.0.0.1:49180`; der gemeinsame Listener ist damit
  ausschließlich lokal erreichbar. Für Internetzugriff ist ein vorgeschalteter
  Reverse Proxy erforderlich.
- Ein aktivierter Timer-Kalender darf ausschließlich an eine Loopback-Adresse
  (`localhost`, `127.0.0.1` oder `::1`) binden. Andere Bind-Adressen werden
  beim Start abgelehnt, weil `/timer` bewusst nicht an die API-Authentifizierung
  gebunden ist. Für Netzwerkzugriffe auf den Kalender ist ein vorgeschalteter
  zugriffsgeschützter Proxy erforderlich.
- Eine aktivierte API ohne Authentifizierung darf nur an eine Loopback-Adresse
  binden. Bei einer anderen Bind-Adresse muss `api.authentication.enabled` oder
  der Legacy-Schlüssel `api.api_key` gesetzt sein; mit aktiviertem Kalender ist
  eine Nicht-Loopback-Adresse unabhängig davon unzulässig.
- `api.authentication.enabled` aktiviert die Prüfung über `X-API-Key` oder
  `Authorization: Bearer <schlüssel>`.
- Schreibende Methoden (`POST`, `PUT`, `PATCH`, `DELETE`) benötigen einen
  gültigen Token. `GET`, `HEAD` und `OPTIONS` sind standardmäßig anonym;
  einzelne Routen lassen sich mit `api.Route(..., true)` ausdrücklich
  schützen. Ein mitgesendeter ungültiger Token wird immer mit `401` abgelehnt.
- Optional kann die VBB `OnAccess(ip)` definieren. VBXD ruft die Funktion für
  jede eingehende Anfrage auf; `False` oder ein Fehler wird mit `403`
  abgewiesen. Fehlt die Funktion, gibt es keine zusätzliche IP-Einschränkung.
  Die Prüfung gilt für den gesamten Listener und damit sowohl für die API als
  auch für den Timer-Kalender. `api.IPMatch` unterstützt dabei einzelne
  Adressen und CIDR-Netze (IPv4/IPv6).
- `allowed_methods` begrenzt die erlaubten HTTP-Methoden.
- `api.permissions.read` (Standard `true`) erlaubt `GET`- und `HEAD`-Anfragen.
  Bei `false` werden lesende Anfragen mit `403` abgelehnt. Authentifizierung
  und Berechtigung sind unabhängig: Ein gültiger Token allein schaltet keine
  Aktion frei.
- `api.permissions.services` wird nicht mehr ausgewertet. Die Dienststeuerung
  (`service.Start`, `service.Stop`, `service.Restart`) wird ausschließlich über
  `system_services.allowed` freigegeben (Abschnitt 4.3). Die Prüfung greift
  auch bei direkten Aufrufen aus der VBB und lässt sich nicht durch eine
  ausgetauschte VBB umgehen. Verweigerungen und Ausführungsfehler landen im
  Protokoll.
- `GET /` ist die automatisch von VBXD registrierte interne Systemroute des API
  Explorers. Die Oberfläche orientiert sich an den FastAPI-Docs (Swagger UI):
  einspaltige, nach Herkunft gruppierte, aufklappbare Operationskarten mit
  methodenfarbigen Zeilen, Lock-Symbol für Routen mit `RequireAuth` und
  Testclient direkt am Endpunkt.
  Die HTML-Seite wird bei jedem Aufruf aus dem zentralen Routenregister erzeugt
  und zeigt alle internen und VBB-Routen mit Methode, Pfad, Handler und Herkunft
  (`VBXD` oder `VBB`); überschriebene Systemrouten erscheinen nur einmal. Die
  Explorer-Route `GET /` selbst wird nicht in der Endpunktübersicht aufgeführt.
  Die Einträge sind nach HTTP-Methode und Pfad filterbar. Der integrierte Testclient
  führt Requests erst nach ausdrücklicher Benutzeraktion über `Try it out` und
  `Execute` aus und zeigt Status, Header, Body und Antwortzeit. Er nutzt denselben
  HTTP-Server und erhält keine zusätzlichen Berechtigungen; ein eingegebener
  Bearer-Token wird nicht dauerhaft im Browser gespeichert. Die Route unterliegt
  denselben Sicherheitsregeln wie die übrigen API-Endpunkte:
  Bearer-Authentifizierung, `OnAccess` und `api.permissions.read`.
  Der Explorer gehört fest zur aktivierten API. Es gibt keine separate
  Konfiguration `api.explorer.enabled`; ohne `api.enabled: true` und
  `api.Start()` bleiben Routenregister, `/health` und Explorer für die API
  deaktiviert, während ein separat aktivierter Timer-Kalender unberührt bleibt.
  Die Route `GET /`
  ist exklusiv dem API Explorer vorbehalten, kann nicht durch die VBB
  überschrieben werden und wird auch nicht in der Endpunktübersicht angezeigt.
  Jede VBB-Registrierung des Pfads `/` wird unabhängig von der Methode mit dem
  Fehler `Route "/" is reserved by the VBXD API Explorer.` abgelehnt.
- `GET /timer` ist die automatisch von VBXD registrierte Timer-Kalenderansicht.
  Sie zeigt die geplanten Ausführungstage der in diesem Dienst tatsächlich
  registrierten Timer als Monatskalender:
  - Der Zeitraum lässt sich über die Auswahl `3 Monate` (Standard, aktueller
    Monat plus zwei Folgemonate), `6 Monate`, `9 Monate` oder `Alle` wählen.
    `Alle` zeigt Januar bis Dezember eines über eine separate Jahresauswahl
    gewählten Kalenderjahres; vergangene und künftige Jahre sind verfügbar.
  - `Zurück` und `Vorwärts` verschieben bei 3/6/9 Monaten das rollierende
    Zeitfenster und wechseln bei `Alle` das Kalenderjahr; Monats- und
    Jahresgrenzen werden korrekt behandelt.
  - Die Monate werden nebeneinander dargestellt und bei größeren Zeiträumen
    automatisch umgebrochen. Jeder Monatskasten wird auf sechs Kalenderwochen
    aufgefüllt und ist dadurch unabhängig von Monatslänge und Wochentagen
    einheitlich hoch. Die Wochen beginnen am Montag; Monats- und
    Wochentagsnamen sind deutsch. Das Layout ist kompakt und passt sich auch an
    schmalen Anzeigen an.
  - Jeder Timer erhält eine feste, aus einer stabilen Namenssortierung
    abgeleitete Farbe. Mehrere Timer am selben Tag werden durch mehrere
    Farbmarkierungen dargestellt; die Legende ordnet Farben und Timernamen zu.
    Timer ohne geplante Ausführung im angezeigten Zeitraum erscheinen nicht als
    Ereignis und nicht in der Legende.
  - Ein Klick auf einen Kalendertag zeigt die an diesem Tag geplanten Timer als
    reine Namensliste ohne Uhrzeiten.
  - Die Daten werden ausschließlich lesend über die bestehende
    Timerverwaltung der Runtime ermittelt; jeder Dienst sieht nur seine eigenen
    Timer. Die Ansicht legt keine zweite Timerverwaltung an und startet oder
    verändert keine Timer. Die öffentliche Timer-API bleibt unverändert.
  - Alle HTML-, CSS- und Skriptressourcen sind in VBXD eingebettet; es werden
    keine externen CDNs oder Ressourcen benötigt.
  - Die Kalenderberechnung liegt zentral im Paket `vbxd/timercalendar` und
    arbeitet mit einer übergebenen Zeitzone. Die Behandlung der Zeitumstellung
    ist derzeit nicht Teil der Kalenderansicht; die Struktur erlaubt eine
    spätere Erweiterung ohne grundlegenden Umbau.
  - Die Route übernimmt die API-Authentifizierung nicht: Ein API-Token oder
    `api.permissions.read` ist weder erforderlich noch wirksam. Sie ist
    ausschließlich lesend (`GET`, `HEAD`), nutzt die gemeinsame
    Transportprüfung `OnAccess(ip)` und liefert die Ansicht mit strengen
    Sicherheitsheadern (u. a. `Content-Security-Policy` ohne externe Quellen,
    `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
    `Referrer-Policy` und `Cache-Control: no-store`) aus. Wegen dieser vom
    API-Schutz getrennten Zugriffsregeln ist ein aktivierter Kalender auf
    Loopback-Bindungen beschränkt (Abschnitt 4.5). Die Route ist exklusiv
    VBXD vorbehalten; jede VBB-Registrierung des Pfads `/timer` wird unabhängig
    von der Methode mit dem Fehler
    `Route "/timer" is reserved by the VBXD Timer calendar.` abgelehnt.
- `GET /health` ist die automatisch von VBXD registrierte interne Systemroute.
  Sie antwortet mit JSON (`status`, `service`, `started`, `uptime`), wobei
  `status` ausschließlich `ok` (HTTP `200`) oder `notok` (HTTP `503`, optional
  mit `reason`) kennt. Die Route unterliegt denselben Sicherheitsregeln wie die
  übrigen API-Endpunkte: Bearer-Authentifizierung, `OnAccess` und
  `api.permissions.read`; es gibt keine Sonderbehandlung. Eine VBB kann die
  Route über `api.Route("GET", "/health", "GetHealth")` gezielt überschreiben;
  ohne eigene Registrierung bleibt der Standard aktiv.
- Nur ausdrücklich über `api.Route` registrierte Pfade werden bedient; alle
  anderen Anfragen enden mit `404` (Ausnahmen: die internen Systemrouten `/`,
  `/health` und `/timer`). Doppelte Registrierungen anderer Routen werden mit
  Fehler abgelehnt und nicht stillschweigend überschrieben; `/health` ist die
  einzige gezielte Überschreibungsausnahme. Die Root-Route `/` und der
  Kalenderpfad `/timer` sind exklusiv VBXD vorbehalten. VBXD reserviert kein
  pauschales Präfix wie `/api/`.
- Die Dienste laufen unter dem Konto des VBXD-Dienstes; die API erweitert
  dessen Berechtigungen nicht.
- `tls_cert` und `tls_key` aktivieren HTTPS für den gemeinsamen Listener.
- `api.Start()` aktiviert die API-Routen und kehrt nur nach erfolgreicher
  Initialisierung erfolgreich zurück. Läuft der gemeinsame Listener bereits
  für den Timer-Kalender, wird er mitgenutzt und die API lediglich
  freigegeben. Bind-Adresse und bei HTTPS Zertifikat und Schlüssel werden
  synchron geprüft; ein ungültiges Paar führt zu einem Startfehler. Ein
  späterer erfolgreicher Start setzt einen vorherigen API-Startfehler zurück,
  und ein abgeschlossenes `api.Stop()` hinterlässt keinen veralteten
  Fehlerzustand. `api.Stop()` nimmt nur die API-Routen zurück; bei aktiviertem
  Kalender bleibt der gemeinsame Listener bis zum Dienstende bestehen.
- `max_body_bytes` begrenzt eingehende Anfragen.

Die Prüfreihenfolge lautet: `OnAccess`, Methode, Route und Aktivierungszustand,
bei API-Routen anschließend Authentifizierung und Berechtigung, danach der
Handler. Nicht aktivierte Routen enden vor der Authentifizierung mit `404`. Bei
fehlender Berechtigung wird der Handler nicht aufgerufen. Die Berechtigungen
stammen ausschließlich aus der JSON-Datei; die VBB kann sie weder erweitern
noch überschreiben.

### 7.1 Token-Erzeugung

`vbxd token` erzeugt einen neuen API-Token mit 256 Bit Entropie aus
`crypto/rand` und gibt ihn vollständig auf der Konsole aus:

```text
API Token:
vbx_api_...
```

Der Token ist Base64URL ohne Padding und trägt das Präfix `vbx_api_`. Jeder
Aufruf liefert einen neuen Token. Der Befehl ist von der Dienstkonfiguration
unabhängig: Er lädt keine `config.json`, liest und verändert weder Dateien noch
Registry-Einträge und setzt keine Dienstinstallation voraus. Speicherung und
Übernahme des Tokens sind separate Aufgaben.

## 8. Fehlstartschutz

VBXD begrenzt aufeinanderfolgende fehlgeschlagene Dienststarts
plattformübergreifend auf fünf Versuche. Erfasst wird der gesamte Dienststart:
Fehler beim Laden und Prüfen der Konfiguration, beim Einrichten des Loggings,
bei der API-Schlüsselvorbereitung, beim Erzeugen der Runtime, während
`Runtime.Start` (einschließlich eines dauerhaft fehlschlagenden `OnStart`) und
beim Dienststart. Panics im Startvorgang werden protokolliert, als Fehlstart
gezählt und beenden den Start kontrolliert. Ein erfolgreicher Start setzt den
Zähler zurück; die Ursache des letzten Fehlers bleibt im Log und im Zustand des
Zählers nachvollziehbar.

### 8.1 Windows

Für Windows-Dienste mit Starttyp `Automatisch` zählt VBXD aufeinanderfolgende
erfolglose Starts im bestehenden Registry-Zähler. Nach fünf Fehlstarts wird der
Windows-Starttyp von `Automatisch` auf `Manuell` gesetzt, der Dienst bleibt
gestoppt und der Vorgang wird als sicherheitsrelevanter Fehler protokolliert
(Datei-Log und unter Windows zusätzlich im Ereignisprotokoll). Bestehende
SCM-Recovery-Aktionen werden dabei entfernt, damit sie den Fehlstartschutz
nicht umgehen oder eine Neustartschleife verursachen. Ein erfolgreicher Start
setzt den Zähler zurück.

Der Dienstprozess versucht die Änderung selbst; fehlen ihm die Rechte
(`SERVICE_CHANGE_CONFIG`), wird ein kritischer Eintrag mit Ursache
geschrieben, ohne den ursprünglichen Startfehler zu verdecken. Der Schutz ist
eine interne Dienstfunktion; ein separater CLI-Befehl
`vbxd service failguard` existiert nicht mehr. Die Auswertung erfolgt beim
Dienststart.

Die JSON-Datei wird dabei nicht verändert; die tatsächliche
Windows-Dienstkonfiguration bleibt maßgeblich. Die Rücksetzung erfolgt nicht
automatisch, sondern durch einen Administrator.

### 8.2 Linux und systemd

Unter Linux führt VBXD den Fehlstartzähler selbst in einer JSON-Datei unter
`<VBXD_HOME>/state/failstarts/<name>.json` (im Standard-Datenverzeichnis, z. B.
`~/.config/vbxd/state/failstarts/`). Er bleibt über Prozess- und
Systemneustarts erhalten. Geschrieben wird über eine temporäre Datei und
Umbenennung; gespeichert werden Zählerstand, letzte Fehlerursache und
Zeitstempel.

Die erzeugte systemd-Unit behält `Restart=on-failure` und `RestartSec=5` und
setzt `StartLimitIntervalSec=0`. Damit ist die systemd-eigene Startbegrenzung
bewusst deaktiviert: VBXD ist für Zählung und Grenze allein zuständig, systemd
startet nur bei einem Fehler-Exitcode erneut. So konkurrieren nicht zwei
Zählungen mit unterschiedlichen Zeitfenstern.

Nach dem fünften Fehlstart beendet sich der Prozess mit Exit-Code 0. systemd
startet bei `Restart=on-failure` nur nach einem Fehler-Exitcode neu, nicht nach
Exit-Code 0; eine automatische Neustartschleife entsteht nicht. Ein späterer
ausdrücklicher `systemctl start vbxd-<name>.service` wird als manueller
Startversuch zugelassen. Ist die Ursache behoben, läuft der Dienst und der
Zähler wird auf 0 zurückgesetzt. Schlägt auch der manuelle Versuch fehl,
bleibt der Zähler auf der Grenze, die letzte Ursache wird aktualisiert und der
Prozess endet erneut mit Exit-Code 0, sodass kein automatischer Neustart
einsetzt.

Kann der Fehlstartzähler nicht gelesen oder geschrieben werden, protokolliert
VBXD die Ursache kritisch. Nach einem fehlgeschlagenen Start wird dann kein
automatischer Neustart zugelassen (Exit-Code 0), damit ohne funktionierende
Persistenz keine unbegrenzte Neustartschleife entsteht; ein manueller Start
bleibt möglich.

### 8.3 Container

Im Container gelten dieselben Regeln. Der Zähler liegt unter `VBXD_HOME`, im
Beispiel `/var/lib/vbxd/state/failstarts/vbxd.json`, also im persistenten Named
Volume `vbxd_data`. Er überlebt damit Container-Neustarts, Neuerstellungen und
`docker compose down` (sofern das Volume nicht mit `-v` gelöscht wird).

`compose.vbxd.yaml` verwendet `restart: on-failure` ohne Retry-Zahl. Docker
startet den Container damit nur nach einem Fehler-Exitcode neu; nach dem
fünften Fehlstart liefert VBXD Exit-Code 0 und Docker startet nicht weiter.
`restart: unless-stopped` oder `always` wären ungeeignet, weil sie den
Container auch nach Exit-Code 0 neu starten. Eine zusätzliche
Retry-Begrenzung der Container-Runtime (`on-failure:N`) wird bewusst nicht
verwendet, damit nicht Runtime und VBXD denselben Fehler unabhängig zählen.
Die Verantwortung ist getrennt: VBXD zählt Fehlstarts, setzt bei Erfolg
zurück und beendet nach der Grenze sauber; die Container-Runtime startet nur
bei einem Fehler-Exitcode automatisch neu.

Ein manueller Neustart nach Behebung der Ursache ist über
`docker compose -f compose.vbxd.yaml start vbxd`, `docker restart vbxd` oder
`docker compose -f compose.vbxd.yaml up -d` möglich. Ein Start bei
Zählerstand 5 wird als manueller Versuch ausgeführt; bei Erfolg wird der
Zähler zurückgesetzt.

## 9. Protokollierung

Reguläre Logausgaben erfolgen ausschließlich in die konfigurierte Logdatei.
Eine Konsolenausgabe gibt es nicht. Die Logdatei rotiert optional nach Größe
oder täglich; archivierte Dateien tragen die Endung `.log.bak` (Abschnitt 4.4).
Unter Windows erhält zusätzlich das Ereignisprotokoll die festgelegten
Fehlerereignisse (Abschnitt 9.2).

### 9.1 Frühe Startprotokollierung

Der Dienststart ist so aufgebaut, dass Fehler schon vor der Runtime
nachvollziehbar protokolliert werden:

1. Konfigurationsdatei einlesen und normalisieren (`decodeConfig`, ohne die
   inhaltliche Prüfung abzuschwächen).
2. Logging-Grundkonfiguration und Logpfade ermitteln.
3. Logger öffnen, sobald dies mit den vorhandenen Daten möglich ist.
4. Signaturschlüssel und übrige Konfigurationsregeln prüfen (`Validate`).
5. Runtime initialisieren (`PrepareAPIKey`, `NewRuntime`).
6. Dienst über den Betriebssystem-Dienstmanager starten.

Kann die Konfiguration nicht gelesen oder ausgewertet werden, schreibt VBXD
über einen Ersatzlogger in das Standard-Logverzeichnis
(`<VBXD_HOME>/logs/<name>.log`). Dasselbe gilt, wenn die konfigurierte
Logdatei nicht angelegt werden kann oder der Log-Level ungültig ist. Die
eigentliche Konfigurationsprüfung wird dabei nicht abgeschwächt: Nach dem
Öffnen des Loggers läuft die unveränderte `Validate`-Prüfung; ein Fehler
verhindert den Start.

Protokolliert werden unter anderem:

- fehlende oder ungültige Konfigurationsdatei,
- fehlerhafte Logging-Konfiguration und nicht anlegbare Logdatei,
- `VBX_SIGN_DIR` gesetzt, aber ohne gültigen Schlüssel,
- fehlende oder ungültige `id_sig.pub` mit Quelle, Verzeichnis und erwarteter
  Datei,
- fehlende, ungültige oder nicht vertrauenswürdige Programmsignatur.

Kritische Startfehler gehen zusätzlich in das Windows-Ereignisprotokoll. Die
Datei-Protokollierung bleibt die primäre, ausführliche Quelle.

### 9.2 Windows-Ereignisprotokoll

Unter Windows protokolliert VBXD die wichtigen **Fehlerereignisse** ohne
gesonderten Konfigurationsschalter im Windows-Protokoll `Anwendung`.
Erfolgreiche Dienststarts und reguläre Dienstenden werden dort nicht
eingetragen; Windows beziehungsweise der Service Control Manager dokumentiert
den Dienstlebenszyklus bereits im Systemprotokoll. VBXD schreibt niemals eigene
Einträge in das Systemprotokoll.

Normale Programmmeldungen, Warnungen, Debug-Ausgaben, Timer-Aufrufe und
einzelne HTTP-Anfragen erscheinen nicht im Ereignisprotokoll; sie bleiben im
normalen Log. Pro fehlgeschlagenem Vorgang entsteht genau ein Eintrag mit der
Ursache; spezifische und allgemeine Startmeldungen werden nicht doppelt
geschrieben. Die Einstellung `log.level` beeinflusst das Ereignisprotokoll
nicht.

Alle VBX-Dienste verwenden die gemeinsame Ereignisquelle `VBX`. Der konkrete
Dienstname steht zusätzlich in jedem Eintrag. Die Quelle wird bei der
Installation idempotent registriert und beim Deinstallieren des letzten
VBX-Dienstes entfernt; der laufende Dienst benötigt keine Administratorrechte.

Zur Quelle gehört eine Nachrichtendatei unter
`%ProgramData%\VBX\vbxmsg-1.dll`. Sie enthält für alle VBX-Event-IDs die
Formatzeichenkette `%1`, sodass Windows den von VBXD übergebenen Meldungstext
als Beschreibung anzeigt. Ohne diese Datei würden IDs außerhalb von 1–1000 als
„Beschreibung nicht gefunden“ erscheinen. Die Datei wird bei der Installation
erzeugt; eine beschädigte oder veraltete Datei wird ersetzt. Mit

```text
vbxd service eventlog
```

lässt sich die Registrierung als Administrator reparieren, ohne einen Dienst
neu zu installieren.

| Event-ID | Ereignis | Level |
|---:|---|---|
| 1100 | `ServiceStartFailed` | Error |
| 1101 | `RuntimeFatalError` | Error |
| 1102 | `ApiStartFailed` | Error |
| 1103 | `ApiKeyLoadFailed` | Error |
| 1104 | `ServiceUnexpectedStop` | Error |
| 1105 | `ServiceStopFailed` | Error |
| 1106 | `SecurityOperationFailed` | Error |

Die IDs 1000 (`ServiceStarted`), 1001 (`ServiceStopped`) und 1200
(`ServiceWarning`) sind für frühere Erfolgs- und Warnmeldungen reserviert und
werden nicht mehr geschrieben. Alle IDs und technischen Ereignisnamen bleiben
dauerhaft stabil und werden nicht für andere Bedeutungen wiederverwendet. Ein
Eintrag hat diesen Aufbau:

```text
EventID=1102
Event=ApiStartFailed
Service=DemoDienst
Level=Error
Version=1.0.0
Message=...
Code=1102
```

`Code` wird nur bei Fehlern geschrieben. Fehler beim Schreiben ins
Ereignisprotokoll werden einmal im normalen Log vermerkt und deaktivieren die
EventLog-Senke; der Dienstbetrieb läuft weiter. Vertrauliche Werte wie
API-Schlüssel, Tokens oder Passwörter werden nie protokolliert.

## 10. Signierung und Verifikation

VBXC signiert erzeugte `.vbb`-Dateien mit ML-DSA-65 (FIPS 204) über die PQC-Signierungsinfrastruktur (`vbx-plugins/pqc`, `id_sig`/`id_sig.pub`). Die Signatur liegt in einer abgetrennten Datei `<program>.sig` (Base64, Zeile am Ende). **Dienstprogramme für VBXD werden automatisch signiert**; interaktive Programme für VBXR bleiben unsigniert.

Die Signierident