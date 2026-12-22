' ============================================================
' VBX API-Client: Speicherbelegung über die VBXD-API abfragen
' ============================================================
'
' Dieses Programm läuft mit VBXR bzw. direkt über VBXC und ruft
' den HTTP-Endpunkt des Dienstes "ApiDemo" auf.
'
'   vbxc Client.vb
'
' Der Dienst muss laufen:
'   sc.exe start ApiDemo
' ============================================================

#use api,json,map,string

' Adresse aus vbxd.json (http.bind)
Dim baseUrl = "http://127.0.0.1:49180"

' Bei aktivierter Authentifizierung hier den API-Schlüssel eintragen.
' Der Schlüssel gehört nicht in den Quelltext eines Produktivdienstes.
Dim token = ""

Dim headers = map.Create()
If token <> "" Then
    map.Set(headers, "Authorization", "Bearer " & token)
End If

Dim response = api.Get(baseUrl & "/api/disks", headers)

If IsError(response) Then

    Println "API nicht erreichbar: " & ErrorText(response)
    Println "Läuft der Dienst? Start mit: sc.exe start ApiDemo"

ElseIf response["status"] <> 200 Then

    Println "HTTP-Fehler " & response["status"]
    Println response["body"]

Else

    Dim data = json.FromJSON(response["body"])

    Println "Speicherbelegung der Festplatten"
    Println "Zeitpunkt:  " & data["timestamp"]
    Println "Laufwerke:  " & data["count"]
    Println ""
    Println string.PadRight("Laufwerk", 12) & _
            string.PadRight("Gesamt", 12) & _
            string.PadRight("Belegt", 12) & _
            string.PadRight("Frei", 12) & _
            "Auslastung"
    Println "----------------------------------------------------------"

    For Each disk In data["disks"]
        Println string.PadRight(disk["drive"], 12) & _
                string.PadRight(disk["total_human"], 12) & _
                string.PadRight(disk["used_human"], 12) & _
                string.PadRight(disk["free_human"], 12) & _
                Format(disk["used_percent"], "0.0") & " %"
    Next

End If
