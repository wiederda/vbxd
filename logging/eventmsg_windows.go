//go:build windows

package logging

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Die Ereignisquelle VBX nutzt eine eigene Nachrichtendatei. Windows löst die
// Beschreibung eines Ereignisses anhand der Event-ID aus einer
// RT_MESSAGETABLE-Ressource auf. EventCreate.exe deckt nur die IDs 1-1000 ab;
// die VBX-IDs 1001 und 1100-1200 würden dort als "Beschreibung nicht
// gefunden" erscheinen.
const (
	messageFileVersion = "1"
	messageIDLow       = 1000
	messageIDHigh      = 1999
)

// messageFilePath liefert den stabilen Ablageort der Nachrichtendatei. Der
// Pfad liegt unter ProgramData, damit alle VBX-Dienste dieselbe Datei nutzen
// und die Ereignisquelle unabhängig vom Installationsverzeichnis bleibt.
func messageFilePath() string {
	dir := os.Getenv("ProgramData")
	if dir == "" {
		dir = `C:\ProgramData`
	}
	return filepath.Join(dir, "VBX", "vbxmsg-"+messageFileVersion+".dll")
}

// ensureMessageFile erzeugt die Nachrichtendatei, falls sie fehlt. Die Datei
// enthält keine ausführbaren Anteile, sondern ausschließlich eine
// Ressourcen-Sektion mit der Nachrichtentabelle.
func ensureMessageFile() (string, error) {
	path := messageFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	data := messageFileBytes()
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return path, nil
	}
	// Eine veraltete oder beschädigte Datei wird ersetzt. Ist sie noch von
	// einem laufenden Dienst geöffnet, bleibt die vorhandene Datei als
	// Rückfall erhalten.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if info, statErr := os.Stat(path); statErr == nil && info.Size() > 0 {
			return path, nil
		}
		return "", err
	}
	return path, nil
}

// messageFileBytes baut eine minimale PE-Datei mit einer RT_MESSAGETABLE-
// Ressource. Jede Event-ID im Bereich 1000-1999 erhält die Formatzeichenkette
// "%1"; Windows setzt dort den vom Dienst übergebenen Meldungstext ein.
func messageFileBytes() []byte {
	machine, pe32plus := messageFileMachine()
	return buildMessagePE(machine, pe32plus)
}

// messageFileMachine bestimmt die Architektur der Nachrichtendatei. Die
// Windows-Ereignisanzeige lädt die Datei in ihren eigenen Prozess; deshalb
// muss sie zur Architektur des Betriebssystems passen, nicht zu der eines
// eventuell als 32-Bit-Prozess laufenden vbxd.
func messageFileMachine() (uint16, bool) {
	const (
		machineI386  = 0x014c
		machineAMD64 = 0x8664
		machineARM   = 0x01c4
		machineARM64 = 0xaa64
	)
	arch := runtime.GOARCH
	if arch == "386" || arch == "arm" {
		var wow64 bool
		if err := windows.IsWow64Process(windows.CurrentProcess(), &wow64); err == nil && wow64 {
			if arch == "386" {
				return machineAMD64, true
			}
			return machineARM64, true
		}
		if arch == "386" {
			return machineI386, false
		}
		return machineARM, false
	}
	if arch == "arm64" {
		return machineARM64, true
	}
	return machineAMD64, true
}

func buildMessageTable(low, high uint32) []byte {
	count := int(high - low + 1)
	text := utf16.Encode([]rune("%1\x00"))
	entryLen := 4 + len(text)*2
	headerLen := 4 + 12 // eine MESSAGE_RESOURCE_BLOCK
	buf := make([]byte, headerLen+count*entryLen)

	binary.LittleEndian.PutUint32(buf[0:], 1) // NumberOfBlocks
	binary.LittleEndian.PutUint32(buf[4:], low)
	binary.LittleEndian.PutUint32(buf[8:], high)
	binary.LittleEndian.PutUint32(buf[12:], uint32(headerLen))

	off := headerLen
	for id := low; id <= high; id++ {
		binary.LittleEndian.PutUint16(buf[off:], uint16(entryLen))
		binary.LittleEndian.PutUint16(buf[off+2:], 1) // MESSAGE_RESOURCE_UNICODE
		for i, c := range text {
			binary.LittleEndian.PutUint16(buf[off+4+i*2:], c)
		}
		off += entryLen
	}
	return buf
}

func buildResourceSection(msg []byte) []byte {
	var b bytes.Buffer
	writeResourceDirHeader(&b, 1)
	binary.Write(&b, binary.LittleEndian, uint32(11))         // RT_MESSAGETABLE
	binary.Write(&b, binary.LittleEndian, uint32(0x80000018)) // -> Typverzeichnis
	writeResourceDirHeader(&b, 1)
	binary.Write(&b, binary.LittleEndian, uint32(1))          // Nachrichtentabelle 1
	binary.Write(&b, binary.LittleEndian, uint32(0x80000030)) // -> Sprachverzeichnis
	writeResourceDirHeader(&b, 1)
	binary.Write(&b, binary.LittleEndian, uint32(0x0409))      // en-US
	binary.Write(&b, binary.LittleEndian, uint32(0x48))        // -> Dateneintrag
	binary.Write(&b, binary.LittleEndian, uint32(0x1000+0x58)) // OffsetToData
	binary.Write(&b, binary.LittleEndian, uint32(len(msg)))
	binary.Write(&b, binary.LittleEndian, uint32(0)) // CodePage
	binary.Write(&b, binary.LittleEndian, uint32(0)) // Reserved
	b.Write(msg)
	return b.Bytes()
}

func writeResourceDirHeader(b *bytes.Buffer, ids uint16) {
	binary.Write(b, binary.LittleEndian, uint32(0)) // Characteristics
	binary.Write(b, binary.LittleEndian, uint32(0)) // TimeDateStamp
	binary.Write(b, binary.LittleEndian, uint16(0)) // MajorVersion
	binary.Write(b, binary.LittleEndian, uint16(0)) // MinorVersion
	binary.Write(b, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
	binary.Write(b, binary.LittleEndian, ids)
}

func buildMessagePE(machine uint16, pe32plus bool) []byte {
	res := buildResourceSection(buildMessageTable(messageIDLow, messageIDHigh))
	const (
		fileAlign = 0x200
		sectAlign = 0x1000
	)
	optSize := uint32(0xE0)
	if pe32plus {
		optSize = 0xF0
	}
	headersSize := align(uint32(0x80+4+20+optSize+40), fileAlign)
	rawSize := align(uint32(len(res)), fileAlign)
	imageSize := sectAlign + align(uint32(len(res)), sectAlign)

	var b bytes.Buffer
	dos := make([]byte, 0x80)
	copy(dos, "MZ")
	binary.LittleEndian.PutUint32(dos[0x3C:], 0x80)
	b.Write(dos)
	b.WriteString("PE\x00\x00")

	characteristics := uint16(0x0002 | 0x2000) // EXECUTABLE_IMAGE | DLL
	if pe32plus {
		characteristics |= 0x0020 // LARGE_ADDRESS_AWARE
	} else {
		characteristics |= 0x0100 // 32BIT_MACHINE
	}
	binary.Write(&b, binary.LittleEndian, machine)
	binary.Write(&b, binary.LittleEndian, uint16(1)) // NumberOfSections
	binary.Write(&b, binary.LittleEndian, uint32(0)) // TimeDateStamp
	binary.Write(&b, binary.LittleEndian, uint32(0)) // PointerToSymbolTable
	binary.Write(&b, binary.LittleEndian, uint32(0)) // NumberOfSymbols
	binary.Write(&b, binary.LittleEndian, uint16(optSize))
	binary.Write(&b, binary.LittleEndian, characteristics)

	if pe32plus {
		writeOptionalHeader64(&b, rawSize, imageSize, headersSize, sectAlign, fileAlign)
	} else {
		writeOptionalHeader32(&b, rawSize, imageSize, headersSize, sectAlign, fileAlign)
	}

	// Data directories: nur die Ressourcen-Tabelle ist belegt.
	for i := 0; i < 16; i++ {
		var rva, size uint32
		if i == 2 {
			rva, size = 0x1000, uint32(len(res))
		}
		binary.Write(&b, binary.LittleEndian, rva)
		binary.Write(&b, binary.LittleEndian, size)
	}

	b.WriteString(".rsrc\x00\x00\x00")
	binary.Write(&b, binary.LittleEndian, uint32(len(res))) // VirtualSize
	binary.Write(&b, binary.LittleEndian, uint32(0x1000))   // VirtualAddress
	binary.Write(&b, binary.LittleEndian, rawSize)          // SizeOfRawData
	binary.Write(&b, binary.LittleEndian, headersSize)      // PointerToRawData
	binary.Write(&b, binary.LittleEndian, uint32(0))        // PointerToRelocations
	binary.Write(&b, binary.LittleEndian, uint32(0))        // PointerToLinenumbers
	binary.Write(&b, binary.LittleEndian, uint16(0))        // NumberOfRelocations
	binary.Write(&b, binary.LittleEndian, uint16(0))        // NumberOfLinenumbers
	binary.Write(&b, binary.LittleEndian, uint32(0x40000040))

	if uint32(b.Len()) < headersSize {
		b.Write(make([]byte, headersSize-uint32(b.Len())))
	}
	b.Write(res)
	if pad := rawSize - uint32(len(res)); pad > 0 {
		b.Write(make([]byte, pad))
	}
	return b.Bytes()
}

func writeOptionalHeader64(b *bytes.Buffer, rawSize, imageSize, headersSize, sectAlign, fileAlign uint32) {
	binary.Write(b, binary.LittleEndian, uint16(0x20B))
	binary.Write(b, binary.LittleEndian, uint8(0))
	binary.Write(b, binary.LittleEndian, uint8(0))
	binary.Write(b, binary.LittleEndian, uint32(0)) // SizeOfCode
	binary.Write(b, binary.LittleEndian, rawSize)   // SizeOfInitializedData
	binary.Write(b, binary.LittleEndian, uint32(0)) // SizeOfUninitializedData
	binary.Write(b, binary.LittleEndian, uint32(0)) // AddressOfEntryPoint
	binary.Write(b, binary.LittleEndian, uint32(0)) // BaseOfCode
	binary.Write(b, binary.LittleEndian, uint64(0x180000000))
	binary.Write(b, binary.LittleEndian, sectAlign)
	binary.Write(b, binary.LittleEndian, fileAlign)
	binary.Write(b, binary.LittleEndian, uint16(6))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(6))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint32(0))
	binary.Write(b, binary.LittleEndian, imageSize)
	binary.Write(b, binary.LittleEndian, headersSize)
	binary.Write(b, binary.LittleEndian, uint32(0)) // CheckSum
	binary.Write(b, binary.LittleEndian, uint16(3)) // Subsystem: Windows CUI
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint64(0x100000))
	binary.Write(b, binary.LittleEndian, uint64(0x1000))
	binary.Write(b, binary.LittleEndian, uint64(0x100000))
	binary.Write(b, binary.LittleEndian, uint64(0x1000))
	binary.Write(b, binary.LittleEndian, uint32(0))
	binary.Write(b, binary.LittleEndian, uint32(16))
}

func writeOptionalHeader32(b *bytes.Buffer, rawSize, imageSize, headersSize, sectAlign, fileAlign uint32) {
	binary.Write(b, binary.LittleEndian, uint16(0x10B))
	binary.Write(b, binary.LittleEndian, uint8(0))
	binary.Write(b, binary.LittleEndian, uint8(0))
	binary.Write(b, binary.LittleEndian, uint32(0)) // SizeOfCode
	binary.Write(b, binary.LittleEndian, rawSize)   // SizeOfInitializedData
	binary.Write(b, binary.LittleEndian, uint32(0)) // SizeOfUninitializedData
	binary.Write(b, binary.LittleEndian, uint32(0)) // AddressOfEntryPoint
	binary.Write(b, binary.LittleEndian, uint32(0)) // BaseOfCode
	binary.Write(b, binary.LittleEndian, uint32(0)) // BaseOfData
	binary.Write(b, binary.LittleEndian, uint32(0x10000000))
	binary.Write(b, binary.LittleEndian, sectAlign)
	binary.Write(b, binary.LittleEndian, fileAlign)
	binary.Write(b, binary.LittleEndian, uint16(6))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint16(6))
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint32(0))
	binary.Write(b, binary.LittleEndian, imageSize)
	binary.Write(b, binary.LittleEndian, headersSize)
	binary.Write(b, binary.LittleEndian, uint32(0)) // CheckSum
	binary.Write(b, binary.LittleEndian, uint16(3)) // Subsystem: Windows CUI
	binary.Write(b, binary.LittleEndian, uint16(0))
	binary.Write(b, binary.LittleEndian, uint32(0x100000))
	binary.Write(b, binary.LittleEndian, uint32(0x1000))
	binary.Write(b, binary.LittleEndian, uint32(0x100000))
	binary.Write(b, binary.LittleEndian, uint32(0x1000))
	binary.Write(b, binary.LittleEndian, uint32(0))
	binary.Write(b, binary.LittleEndian, uint32(16))
}

func align(v, a uint32) uint32 {
	return (v + a - 1) &^ (a - 1)
}
