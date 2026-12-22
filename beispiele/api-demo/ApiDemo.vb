' ============================================================
' VBXD API-Demo: Speicherbelegung der Festplatten
' ============================================================
'
' Der Dienst registriert ausschließlich lesende GET-Routen und
' startet den HTTP-Server der VBXD-Runtime.
'
'   GET /api/status          Dienststatus und Systeminformationen
'   GET /api/disks           Alle Laufwerke mit Belegung
'   GET /api/disk/{drive}    Ein Laufwerk, z. B. /api/disk/C
'   GET /api/disk?drive=C    Ein Laufwerk als Query-Parameter
'
' Bauen:
'   vbxc build windows ApiDemo.vb -o ApiDemo.vbb
'
' Konfiguration und weitere Hinweise: siehe README.md
' ============================================================

#use api,computer,json,map,math,string

Dim serviceName = "ApiDemo"
Dim startedAt = ""

' ============================================================
' Dienststart
' ============================================================

Sub OnStart()

    startedAt = date.Now()

    ' Routen müssen vor api.Start() registriert sein.
    api.Route("GET", "/api/status", "GetStatus")
    api.Route("GET", "/api/disks", "GetDisks")
    api.Route("GET", "/api/disk/{drive}", "GetDisk")
    api.Route("GET", "/api/disk", "GetDisk")

    api.Start()

    Println serviceName & " gestartet: " & startedAt

End Sub

' ============================================================
' Dienstende
' ============================================================

Sub OnStop()

    api.Stop()

    Println serviceName & " beendet: " & date.Now()

End Sub

' ============================================================
' GET /api/status
' ============================================================

Function GetStatus(req)

    Dim result = map.Create()

    map.Set(result, "status", "ok")
    map.Set(result, "service", serviceName)
    map.Set(result, "started", startedAt)
    map.Set(result, "now", date.Now())
    map.Set(result, "uptime", UptimeString())
    map.Set(result, "host", ComputerName())
    map.Set(result, "os", computer.Distro())

    Return api.Response(200, json.ToJSON(result), "application/json")

End Function

' ============================================================
' GET /api/disks
' ============================================================

Function GetDisks(req)

    Dim result = map.Create()
    Dim disks = {}
    Dim errors = {}

    For Each drive In computer.Disks()

        ' Nicht jedes gemeldete Laufwerk ist bereit (z. B. leeres
        ' Kartenlesegerät oder optisches Laufwerk ohne Datenträger).
        ' Try/Catch wird im Dienst-Build noch nicht unterstützt;
        ' deshalb wird der Fehlerwert direkt mit IsError geprüft.
        If IsError(computer.DiskSpace(drive)) Then
            Dim failure = map.Create()
            map.Set(failure, "drive", drive)
            map.Set(failure, "error", "Laufwerk nicht verfügbar")
            errors = array.Add(errors, failure)
        Else
            disks = array.Add(disks, BuildDiskInfo(drive))
        End If

    Next

    map.Set(result, "status", "ok")
    map.Set(result, "timestamp", date.Now())
    map.Set(result, "count", array.Count(disks))
    map.Set(result, "disks", disks)

    If array.Count(errors) > 0 Then
        map.Set(result, "errors", errors)
    End If

    Return api.Response(200, json.ToJSON(result), "application/json")

End Function

' ============================================================
' GET /api/disk/{drive}
' GET /api/disk?drive=C
' ============================================================

Function GetDisk(req)

    Dim params = req["params"]
    Dim drive = ""

    If map.ContainsKey(params, "drive") Then
        drive = params["drive"]
    Else
        drive = QueryValue(req, "drive")
    End If

    If Trim(drive) = "" Then
        Return api.Response(400, json.ToJSON(ErrorObject("Parameter 'drive' fehlt, z. B. /api/disk/C")), "application/json")
    End If

    Dim path = NormalizeDrive(drive)

    ' IsError prüft den Fehlerwert direkt am Aufruf.
    If IsError(computer.DiskSpace(path)) Then
        Return api.Response(404, json.ToJSON(ErrorObject("Laufwerk nicht verfügbar: " & path)), "application/json")
    End If

    Dim result = map.Create()
    map.Set(result, "status", "ok")
    map.Set(result, "timestamp", date.Now())
    map.Set(result, "disk", BuildDiskInfo(path))

    Return api.Response(200, json.ToJSON(result), "application/json")

End Function

' ============================================================
' Hilfsfunktionen
' ============================================================

' Liefert ein Map-Objekt mit Rohwerten in Bytes, lesbaren Angaben
' und der prozentualen Auslastung eines Laufwerks.
Function BuildDiskInfo(path)

    Dim space = computer.DiskSpace(path)
    Dim total = space(0)
    Dim free = space(1)
    Dim used = space(2)

    Dim percent = 0
    If total > 0 Then
        percent = math.Round(math.PercentOf(used, total), 1)
    End If

    Dim info = map.Create()
    map.Set(info, "drive", path)
    map.Set(info, "total_bytes", total)
    map.Set(info, "free_bytes", free)
    map.Set(info, "used_bytes", used)
    map.Set(info, "used_percent", percent)
    map.Set(info, "total_human", FormatSize(total))
    map.Set(info, "free_human", FormatSize(free))
    map.Set(info, "used_human", FormatSize(used))

    Return info

End Function

' Akzeptiert "C", "C:" und "C:\".
Function NormalizeDrive(value)

    Dim drive = ToUpper(Trim(value))

    If Length(drive) = 1 Then
        drive = drive & ":"
    End If

    If Length(drive) = 2 Then
        If Right(drive, 1) = ":" Then
            drive = drive & "\"
        End If
    End If

    Return drive

End Function

' Liest einen Wert aus dem Query-String der Anfrage.
Function QueryValue(req, key)

    Dim raw = req["query"]
    If raw = "" Then
        Return ""
    End If

    Dim pairs = Split(raw, "&", True)

    For Each pair In pairs
        Dim parts = Split(pair, "=", False)
        If array.Count(parts) >= 1 Then
            If URLDecode(parts(0)) = key Then
                If array.Count(parts) >= 2 Then
                    Return URLDecode(parts(1))
                End If
                Return ""
            End If
        End If
    Next

    Return ""

End Function

' Einheitliche Fehlerantwort.
Function ErrorObject(message)

    Dim result = map.Create()
    map.Set(result, "status", "error")
    map.Set(result, "error", message)
    map.Set(result, "timestamp", date.Now())

    Return result

End Function
