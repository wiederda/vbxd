' Minimaler VBXD-Dienst für den Containerbetrieb.
'
' Bauen für Linux/amd64 (im Repository-Hauptverzeichnis):
'   vbxc build linux deploy/vbxd/BeispielDienst.vb -o deploy/vbxd/BeispielDienst.vbb
'
' Die API-Routen unterliegen den Sicherheitsregeln aus vbxd.json.
' GET / stellt den API Explorer automatisch bereit, GET /health den
' Standard-Healthcheck. Die VBB kann den Healthcheck bei Bedarf über
' api.Route("GET", "/health", "GetHealth") überschreiben.

#use api

Sub OnStart()
    api.Route("GET", "/api/status", "GetStatus")
    api.Start()
End Sub

Sub OnStop()
    api.Stop()
End Sub

Function GetStatus(req)
    Return api.Response(200, "ok", "text/plain; charset=utf-8")
End Function
