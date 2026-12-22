
#use timer

' ================================================
' VBXD Runtime-Testdienst
' ================================================
'
' Testziele:
'   - Dienstlebenszyklus OnStart / OnStop
'   - Mehrere unabhängige Intervall-Timer
'   - Einmaliger Timer
'   - Zeitstempel bei Timer-Ausführungen
'   - Namespace-Aktivierung über #use
'   - folder.Exists()
'   - folder.Size()
'   - Optionale Parameter
'   - If / Else und Boolean-Rückgabewerte
'
' Für den Test mit zwei Diensten:
'   serviceName entsprechend ändern.
'
' ================================================

Dim serviceName = "DemoDienst-A"

Dim testPath = "C:\_Lokale_Daten_ungesichert\_Aufnahmen\OBS"

Dim heartbeatTicks = 0
Dim intervalTicks = 0
Dim oneShotTicks = 0

Dim folderSize = 0
Dim folderSizeHuman = ""


' ================================================
' Dienst starten
' ================================================

Sub OnStart()

    Println "================================"
    Println serviceName & " wird gestartet"
    Println "Startzeit: " & date.Now()
    Println "================================"

    ' --------------------------------------------
    ' Namespace-Test: folder
    ' --------------------------------------------

    Println "Namespace-Test: folder"
    Println "Prüfe Ordner: " & testPath

    If folder.Exists(testPath) = True Then

        folderSize = folder.Size(testPath)
        folderSizeHuman = folder.Size(testPath, True)

        Println "Ordner vorhanden: " & testPath
        Println "Größe (Bytes): " & folderSize
        Println "Größe (Human): " & folderSizeHuman

    Else

        Println "Ordner nicht gefunden: " & testPath

    End If

    ' --------------------------------------------
    ' Timer starten
    ' --------------------------------------------

    Println "Starte Timer ..."

    ' Regelmäßiger Herzschlag alle 5 Sekunden
    timer.Start("heartbeat", 5000)

    ' Zweiter Timer alle 30 Sekunden
    timer.Start("interval30", 30000)

    ' Einmaliger Timer nach 10 Sekunden
    timer.Start("oneshot", 10000, True)

    ' Länger laufender Timer alle 10 Sekunden
    timer.Start("longtask", 10000)

    Println "Alle Timer wurden gestartet"
    Println serviceName & " erfolgreich gestartet"

End Sub

Sub OnTimer_longtask()
    Println "LongTask START"

    Dim i
    For i = 1 To 1000000000
        ' Schleife läuft synchron
    Next

    Println "LongTask ENDE"
End Sub

' ================================================
' Timer: 5 Sekunden
' ================================================

Sub OnTimer_heartbeat()

    heartbeatTicks = heartbeatTicks + 1

    Println "[" & date.Now() & "] " & serviceName & _
    " | Heartbeat #" & heartbeatTicks

End Sub


' ================================================
' Timer: 30 Sekunden
' ================================================

Sub OnTimer_interval30()

    intervalTicks = intervalTicks + 1

    Println "[" & date.Now() & "] " & serviceName & _
    " | Intervall-Timer #" & intervalTicks

End Sub


' ================================================
' Timer: Einmalige Ausführung nach 10 Sekunden
' ================================================

Sub OnTimer_oneshot()

    oneShotTicks = oneShotTicks + 1

    Println "[" & date.Now() & "] " & serviceName & _
    " | Einmaliger Timer ausgelöst #" & oneShotTicks

End Sub


' ================================================
' Dienst beenden
' ================================================

Sub OnStop()

    Println "================================"
    Println serviceName & " wird beendet"
    Println "Endzeit: " & date.Now()

    ' Alle Timer stoppen
    timer.Stop("heartbeat")
    timer.Stop("interval30")
    timer.Stop("oneshot")
    timer.Stop("longtask")

    ' Statistik ausgeben
    Println "Heartbeat-Ausführungen: " & heartbeatTicks
    Println "30-Sekunden-Ausführungen: " & intervalTicks
    Println "Einmalige Ausführungen: " & oneShotTicks

    Println serviceName & " wurde beendet"
    Println "================================"

End Sub
