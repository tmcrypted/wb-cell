package printer

import (
	"log"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

type printerInfo4 struct {
	pPrinterName *uint16
	pServerName  *uint16
	Attributes   uint32
}

func listPrintersWin32() []string {
	var pcbNeeded, pcReturned uint32
	// PRINTER_ENUM_LOCAL (2) | PRINTER_ENUM_CONNECTIONS (4)
	flags := uintptr(2 | 4)

	procEnumPrinters.Call(
		flags,
		0,
		4,
		0,
		0,
		uintptr(unsafe.Pointer(&pcbNeeded)),
		uintptr(unsafe.Pointer(&pcReturned)),
	)
	if pcbNeeded == 0 {
		return nil
	}

	buf := make([]byte, pcbNeeded)
	r1, _, _ := procEnumPrinters.Call(
		flags,
		0,
		4,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(pcbNeeded),
		uintptr(unsafe.Pointer(&pcbNeeded)),
		uintptr(unsafe.Pointer(&pcReturned)),
	)
	if r1 == 0 || pcReturned == 0 {
		return nil
	}

	var names []string
	infoSize := unsafe.Sizeof(printerInfo4{})
	for i := uintptr(0); i < uintptr(pcReturned); i++ {
		info := (*printerInfo4)(unsafe.Pointer(&buf[i*infoSize]))
		if info.pPrinterName != nil {
			name := syscall.UTF16ToString((*[512]uint16)(unsafe.Pointer(info.pPrinterName))[:])
			name = strings.TrimSpace(name)
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// ListInstalledPrinters возвращает список всех принтеров, установленных в Windows
func ListInstalledPrinters() []string {
	// 1. Быстрый нативный Win32 API (работает мгновенно, без вызова powershell.exe)
	if win32List := listPrintersWin32(); len(win32List) > 0 {
		return win32List
	}

	// 2. Резервный вызов через PowerShell (без показа черного окна)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", "Get-Printer | Select-Object -ExpandProperty Name")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	out, err := cmd.Output()
	if err == nil {
		lines := strings.Split(string(out), "\n")
		var result []string
		for _, l := range lines {
			trimmed := strings.TrimSpace(l)
			if trimmed != "" {
				result = append(result, trimmed)
			}
		}
		if len(result) > 0 {
			return result
		}
	}

	return []string{"Xprinter XP-365B"}
}

// DetectBestPrinter автоматически находит подходящий термопринтер среди установленных в Windows
func DetectBestPrinter(configuredName string) (string, []string) {
	printers := ListInstalledPrinters()
	if len(printers) == 0 {
		return configuredName, printers
	}

	// 1. Проверяем, существует ли принтер, указанный в конфиге
	for _, p := range printers {
		if strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(configuredName)) {
			return p, printers
		}
	}

	// 2. Ищем принтер по ключевым словам для Xprinter XP-365b
	xprinterKeywords := []string{
		"xp-365", "xp365", "365b", "365", "xprinter", "xp-",
	}
	for _, kw := range xprinterKeywords {
		for _, p := range printers {
			if strings.Contains(strings.ToLower(p), kw) {
				log.Printf("[Printer] 💡 Автоматически найден принтер Xprinter: '%s' (в конфиге был '%s')\n", p, configuredName)
				return p, printers
			}
		}
	}

	// 3. Ищем любой термопринтер / принтер этикеток
	thermalKeywords := []string{
		"label", "thermal", "barcode", "этикеток", "термо", "tsc", "gprinter", "pos",
	}
	for _, kw := range thermalKeywords {
		for _, p := range printers {
			if strings.Contains(strings.ToLower(p), kw) {
				log.Printf("[Printer] 💡 Найден совместимый термопринтер: '%s'\n", p)
				return p, printers
			}
		}
	}

	// 4. Если ничего подходящего не найдено, возвращаем первое имя и список
	log.Printf("[Printer] ⚠️ Принтер '%s' не найден в системе. Доступные принтеры: %v\n", configuredName, printers)
	return configuredName, printers
}
