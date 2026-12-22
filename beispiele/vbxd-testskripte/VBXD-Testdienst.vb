#use api,timer

' Kleine VBXD-Spielwiese für Dienstlebenszyklus, Timer und HTTP-Routen.
' Die API bindet standardmäßig ausschließlich an Loopback.

Dim heartbeatCount = 0

Sub OnStart()
    Println "VBXD-Testdienst startet"

    api.Route("GET", "/example/status", "Status")
    api.Route("GET", "/example/item/{id}", "Item")
    api.Route("POST", "/example/echo", "Echo")
    api.Start()

    timer.Start("heartbeat", 5000)
    Println "API und Heartbeat-Timer gestartet"
End Sub

Function Status(req)
    Status = api.Response(200, "{""status"":""ok"",""heartbeats"":" & heartbeatCount & "}", "application/json; charset=utf-8")
End Function

Function Item(req)
    Dim itemID = ToString(req["params"]["id"])
    Item = api.Response(200, "item=" & itemID, "text/plain; charset=utf-8")
End Function

Function Echo(req)
    Echo = api.Response(200, ToString(req["body"]), "text/plain; charset=utf-8")
End Function

Sub OnTimer_heartbeat()
    heartbeatCount = heartbeatCount + 1
    Println "Heartbeat #" & heartbeatCount & " um " & date.Now("HH:mm:ss")
End Sub

Sub OnStop()
    Println "VBXD-Testdienst wird beendet"
    timer.Stop("heartbeat")
    api.Stop()
End Sub
