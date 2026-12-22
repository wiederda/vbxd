# VBXD im Container – Beispiel

Dieses Verzeichnis enthält die Konfiguration und ein minimales Dienstprogramm
für `compose.vbxd.yaml` im Repository-Hauptverzeichnis.

## Voraussetzungen

- Docker mit Compose (Linux/amd64)
- Go zum Bauen des VBXD-Images und des Beispielprogramms
- Der Beispiel-API-Schlüssel im Verzeichnis `secrets/vbxd`

## 1. Linux-Programm bauen

Die `.vbb`-Datei ist an Ziel-OS und Architektur gebunden. Für den Container
muss sie für Linux/amd64 erzeugt werden:

Das Programm wird mit VBXC aus dem Repository `vbxc` gebaut. Dort ausführen
und die Ausgabe in dieses Verzeichnis (`<pfad-zu-vbxd>/deploy/vbxd`) schreiben:

```powershell
go run ./cmd/vbxc build linux <pfad-zu-vbxd>/deploy/vbxd/BeispielDienst.vb -o <pfad-zu-vbxd>/deploy/vbxd/BeispielDienst.vbb
```

Unter Linux entsprechend mit der gebauten VBXC-Binary:

```bash
go build -o vbxc ./cmd/vbxc
./vbxc build linux <pfad-zu-vbxd>/deploy/vbxd/BeispielDienst.vb -o <pfad-zu-vbxd>/deploy/vbxd/BeispielDienst.vbb
```

## 2. API-Schlüssel anlegen

Im Container wird `authentication.sec=false` verwendet, weil die geschützte
Windows-Schlüsselablage (DPAPI) unter Linux nicht verfügbar ist. Der Schlüssel
wird als Datei gelesen:

```powershell
New-Item -ItemType Directory -Force secrets\vbxd | Out-Null
# Einen zufälligen Schlüssel erzeugen und speichern:
-join ((48..57) + (65..90) + (97..122) | Get-Random -Count 40 | ForEach-Object { [char]$_ }) |
    Set-Content -NoNewline secrets\vbxd\api-key.txt
```

```bash
mkdir -p secrets/vbxd
head -c 32 /dev/urandom | base64 | tr -d '\n' > secrets/vbxd/api-key.txt
```

Die Datei darf nicht in die Versionsverwaltung gelangen (`/secrets/` ist in
`.gitignore` eingetragen).

## 3. Container starten

```bash
docker compose -f compose.vbxd.yaml up -d --build
```

Status und Health:

```bash
docker compose -f compose.vbxd.yaml ps
curl -H "Authorization: Bearer $(cat secrets/vbxd/api-key.txt)" \
     http://127.0.0.1:8080/health
# Antwort: {"status":"ok","service":"BeispielDienst",...}
```

Geschützte Beispielroute:

```bash
curl -H "Authorization: Bearer $(cat secrets/vbxd/api-key.txt)" \
     http://127.0.0.1:8080/api/status
```

API Explorer:

```bash
curl -H "Authorization: Bearer $(cat secrets/vbxd/api-key.txt)" \
     http://127.0.0.1:8080/
```

Die HTML-Oberfläche orientiert sich an den FastAPI-Docs (Swagger UI), wird aus
dem zentralen Routenregister erzeugt und zeigt alle internen und VBB-Endpunkte
nach Herkunft gruppiert samt Testclient direkt am jeweiligen Endpunkt. Sie ist
wie die API durch den API-Schlüssel geschützt; im Browser kann der Token über
einen vorgeschalteten Client oder eine Header-Erweiterung gesetzt werden. Der
Explorer gehört fest zur aktivierten API und wird ausschließlich über
`api.enabled` ein- oder ausgeschaltet; eine separate Explorer-Konfiguration gibt
es nicht.

Logs:

Reguläre Meldungen werden ausschließlich in die Datei `log.file` geschrieben
(im Beispiel `/var/log/vbxd/beispiel.log` im Volume `vbxd_logs`).
`docker compose logs` enthält daher keine fachlichen Meldungen:

```bash
docker compose -f compose.vbxd.yaml exec vbxd tail -f /var/log/vbxd/beispiel.log
```

Beenden:

```bash
docker compose -f compose.vbxd.yaml down
```

Fehlstartbegrenzung:

Die Compose-Konfiguration verwendet `restart: on-failure`. VBXD zählt
fehlgeschlagene Starts selbst und speichert den Zähler persistent unter
`/var/lib/vbxd/state/failstarts/vbxd.json` im Volume `vbxd_data`. Nach fünf
aufeinanderfolgenden Fehlstarts beendet sich der Prozess mit Exit-Code 0, sodass
Docker den Container nicht weiter automatisch neu startet. Nach Behebung der
Ursache manuell starten:

```bash
docker compose -f compose.vbxd.yaml start vbxd
# oder
docker restart vbxd
```

`restart: unless-stopped` oder `always` sowie eine zusätzliche Retry-Begrenzung
der Container-Runtime nicht verwenden: Sie würden entweder trotz Exit-Code 0
neu starten oder unabhängig von VBXD ein zweites Mal zählen. Ein erfolgreicher
Start setzt den Zähler zurück.

## Verzeichnisse und Persistenz

| Ort | Zweck |
|---|---|
| `deploy/vbxd` | Konfiguration und `.vbb` (read-only in den Container eingebunden) |
| `secrets/vbxd` | API-Schlüsseldatei (read-only) |
| Volume `vbxd_data` | persistente Anwendungsdaten (`/var/lib/vbxd`), inklusive Fehlstartzähler unter `state/failstarts/` |
| Volume `vbxd_logs` | Datei-Logs (`/var/log/vbxd`) |

Die Named Volumes bleiben bei `docker compose down` erhalten. Zum Löschen
zusätzlich `-v` verwenden.

## Hinweise

- Der Container läuft als unprivilegierter Benutzer `10001`.
- Der Containerstart erfolgt ohne Kommandozeilenargumente über
  `VBXD_CONTAINER=1`; die Konfiguration wird über `VBXD_CONFIG` gelesen.
- `http.bind` steht im Beispiel auf `0.0.0.0:8080`, damit die API innerhalb des
  Containers erreichbar ist. Das ist die Container-Ausnahme; im regulären
  Dienstbetrieb ist der gemeinsame Listener standardmäßig an `127.0.0.1:49180`
  gebunden und nicht für eine öffentliche Bindung vorgesehen. Der Timer-Kalender
  (`calendar.enabled`) darf ausschließlich an Loopback-Adressen binden. Die
  Veröffentlichung auf dem Host ist in `compose.vbxd.yaml` standardmäßig auf
  `127.0.0.1` beschränkt.
- `stop_grace_period` ist größer als `shutdown_timeout`; `docker stop` löst den
  kontrollierten Shutdown über SIGTERM aus.
- Für einen anderen Port müssen `http.bind`, `ports` und der Healthcheck
  gemeinsam angepasst werden.
