# API-Demo: Speicherbelegung der Festplatten

Beispiel für die VBXD-HTTP-API. Ein Windows-Dienst stellt die
Speicherbelegung aller Laufwerke über lesende `GET`-Routen bereit.

Grundlage:

- `VBX API.md` – Zieldefinition der API
- `md/api.md` im Repository `vbxc` - Referenz der implementierten Funktionen
- [`docs/VBXD.md`](../../docs/VBXD.md) – Dienst-Runtime und Konfiguration

## Dateien

| Datei | Zweck |
|---|---|
| `ApiDemo.vb` | VBX-Quelltext des Dienstes mit den API-Routen |
| `ApiDemo.vbb` | Fertig gebaute Dienstdatei für Windows/amd64 |
| `vbxd.json` | Dienstkonfiguration (API auf `127.0.0.1:49180`) |
| `Client.vb` | Interaktives VBX-Programm, das die API abfragt |

## Voraussetzungen

- `vbxc` aus dem Repository `vbxc` und `vbxd` aus diesem Repository sind
  installiert oder können dort gebaut werden.
- Für `vbxd service install` und `sc.exe` werden Administratorrechte
  benötigt.
- Der Port `49180` liegt im empfohlenen dynamischen Portbereich und muss
  frei sein.

## 1. Dienst bauen

Die mitgelieferte `ApiDemo.vbb` kann direkt verwendet werden. Nach
Änderungen an `ApiDemo.vb` neu bauen:

```powershell
vbxc build windows ApiDemo.vb -o ApiDemo.vbb
```

`OnStart` und `OnStop` sind vorhanden, deshalb erkennt VBXC das Programm
automatisch als Dienstprogramm.

## 2. Dienst installieren und starten

In einer PowerShell mit Administratorrechten, im Verzeichnis dieser
Beispieldateien:

```powershell
vbxd service install vbxd.json
sc.exe start ApiDemo
sc.exe query ApiDemo
```

Die Konfiguration bleibt an ihrem Platz; VBXD speichert den vollständigen
Pfad in der Dienstkommandozeile. Die Protokolldatei entsteht unter
`logs/ApiDemo.log`.

## 3. Speicherbelegung abfragen

Alle Laufwerke:

```powershell
curl.exe http://127.0.0.1:49180/api/disks
```

Beispielantwort (gekürzt):

```json
{
  "status": "ok",
  "count": 1,
  "timestamp": "06.12.2026 04:21:38",
  "disks": [
    {
      "drive": "C:\\",
      "total_bytes": 493069791232,
      "free_bytes": 64975208448,
      "used_bytes": 428094582784,
      "used_percent": 86.8,
      "total_human": "459.2 GB",
      "free_human": "60.5 GB",
      "used_human": "398.7 GB"
    }
  ]
}
```

Ein einzelnes Laufwerk – wahlweise als Pfadparameter oder Query-Parameter:

```powershell
curl.exe http://127.0.0.1:49180/api/disk/C
curl.exe "http://127.0.0.1:49180/api/disk?drive=D"
```

Dienststatus:

```powershell
curl.exe http://127.0.0.1:49180/api/status
```

Mit PowerShell formatiert:

```powershell
(Invoke-RestMethod http://127.0.0.1:49180/api/disks).disks |
    Format-Table drive, total_human, used_human, free_human, used_percent
```

## 4. VBX-Client verwenden

`Client.vb` läuft mit VBXR beziehungsweise direkt über VBXC und ruft die
API über `api.Get` auf:

```powershell
vbxc Client.vb
```

Ausgabe:

```text
Speicherbelegung der Festplatten
Zeitpunkt:  06.12.2026 04:22:08
Laufwerke:  1

Laufwerk    Gesamt      Belegt      Frei        Auslastung
----------------------------------------------------------
C:\         459.2 GB    398.7 GB    60.5 GB     86,8 %
```

## API-Routen

| Methode | Pfad | Beschreibung |
|---|---|---|
| `GET` | `/api/status` | Status, Startzeit, Uptime, Host und Betriebssystem |
| `GET` | `/api/disks` | Alle Laufwerke inklusive Byte-Werten und Auslastung |
| `GET` | `/api/disk/{drive}` | Ein Laufwerk, z. B. `/api/disk/C` |
| `GET` | `/api/disk?drive=C` | Ein Laufwerk über den Query-Parameter |

Nicht bereite Laufwerke (etwa ein leeres Kartenlesegerät) werden im Feld
`errors` gemeldet, ohne die gesamte Antwort abzubrechen.

## 5. Authentifizierung aktivieren (optional)

Die Demo läuft zunächst ohne Token, ist aber nur an `127.0.0.1` gebunden.

Für einen Bearer-Token die Konfiguration anpassen:

```json
"http": {
  "bind": "127.0.0.1:49180"
},
"api": {
  "enabled": true,
  "authentication": {
    "enabled": true,
    "type": "bearer",
    "sec": false,
    "api_key": "api-key.txt"
  }
}
```

`api-key.txt` im Verzeichnis der Konfiguration anlegen und den Schlüssel
hineinschreiben. Danach den Dienst neu starten:

```powershell
sc.exe stop ApiDemo
sc.exe start ApiDemo
```

Abfrage mit Token:

```powershell
curl.exe -H "Authorization: Bearer <schlüssel>" http://127.0.0.1:49180/api/disks
```

Im Client den Schlüssel bei `Dim token = ""` eintragen. `X-API-Key:
<schlüssel>` wird ebenfalls akzeptiert.

Für den produktiven Betrieb ist `sec: true` vorgesehen: Der Schlüssel
liegt dann DPAPI-verschlüsselt in der Registry. Die einmalige
Initialisierung erfolgt über `vbxd apikey approve vbxd.json`; Einzelheiten
stehen in [`docs/VBXD.md`](../../docs/VBXD.md), Abschnitt 6.

## 6. Dienst beenden und entfernen

```powershell
sc.exe stop ApiDemo
vbxd service uninstall ApiDemo
```

Die Beispieldateien und die Protokolldatei bleiben erhalten.

## Hinweise

- Die Routen sind rein lesend. `GET` verändert weder Dateien noch
  Systemzustand.
- `http.bind` ist bewusst auf `127.0.0.1` beschränkt. Für Zugriffe aus dem
  Netzwerk eine andere Adresse konfigurieren und Authentifizierung sowie
  Firewall-Regeln aktivieren; ein aktivierter Timer-Kalender bleibt auf
  Loopback-Adressen beschränkt.
- `Try/Catch` wird im Dienst-Build derzeit nicht unterstützt. Fehlerwerte
  werden deshalb direkt mit `IsError(...)` geprüft.
