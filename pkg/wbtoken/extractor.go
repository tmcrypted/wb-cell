package wbtoken

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32      = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First        = kernel32.NewProc("Process32FirstW")
	procProcess32Next         = kernel32.NewProc("Process32NextW")
	procOpenProcess           = kernel32.NewProc("OpenProcess")
	procVirtualQueryEx        = kernel32.NewProc("VirtualQueryEx")
	procReadProcessMemory     = kernel32.NewProc("ReadProcessMemory")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
)

const (
	TH32CS_SNAPPROCESS        = 0x00000002
	PROCESS_VM_READ           = 0x0010
	PROCESS_QUERY_INFORMATION = 0x0400
	MEM_COMMIT                = 0x1000
	PAGE_READWRITE            = 0x04
	PAGE_READONLY             = 0x02
	MAX_PATH                  = 260
)

type PROCESSENTRY32W struct {
	DwSize              uint32
	CntUsage            uint32
	Th32ProcessID       uint32
	Th32DefaultHeapID   uintptr
	Th32ModuleID        uint32
	CntThreads          uint32
	Th32ParentProcessID uint32
	PcPriClassBase      int32
	DwFlags             uint32
	SzExeFile           [MAX_PATH]uint16
}

type MEMORY_BASIC_INFORMATION struct {
	BaseAddress       uintptr
	AllocationBase    uintptr
	AllocationProtect uint32
	RegionSize        uintptr
	State             uint32
	Protect           uint32
	Type              uint32
}

var jwtPattern = regexp.MustCompile(`eyJhbGciOiJSUzI1Ni[a-zA-Z0-9_\-\.]+`)

// FindWBPVZProcessIDs возвращает PIDs запущенных процессов WB_PVZ.exe
func FindWBPVZProcessIDs() []uint32 {
	hSnap, _, _ := procCreateToolhelp32.Call(TH32CS_SNAPPROCESS, 0)
	if hSnap == uintptr(syscall.InvalidHandle) || hSnap == 0 {
		return nil
	}
	defer procCloseHandle.Call(hSnap)

	var pids []uint32
	var entry PROCESSENTRY32W
	entry.DwSize = uint32(unsafe.Sizeof(entry))

	r, _, _ := procProcess32First.Call(hSnap, uintptr(unsafe.Pointer(&entry)))
	for r != 0 {
		name := syscall.UTF16ToString(entry.SzExeFile[:])
		if strings.EqualFold(name, "WB_PVZ.exe") || strings.EqualFold(name, "wb_pvz.exe") {
			pids = append(pids, entry.Th32ProcessID)
		}
		r, _, _ = procProcess32Next.Call(hSnap, uintptr(unsafe.Pointer(&entry)))
	}
	return pids
}

// ExtractTokenFromMemory автоматически ищет свежий JWT x-token в оперативной памяти запущенного WB_PVZ.exe
func ExtractTokenFromMemory(expectedPID int64) (string, error) {
	pids := FindWBPVZProcessIDs()
	if len(pids) == 0 {
		return "", fmt.Errorf("процесс WB_PVZ.exe не запущен в системе")
	}

	for _, pid := range pids {
		token, err := scanProcessForToken(pid, expectedPID)
		if err == nil && token != "" {
			return token, nil
		}
	}

	return "", fmt.Errorf("токен авторизации не найден в памяти WB_PVZ.exe")
}

type WBTokenInfo struct {
	Token     string
	SID       string `json:"sid"`
	PID       int64  `json:"pid"`
	XPID      int64  `json:"xpid"`
	S         int    `json:"s"`
	IsRefresh bool   `json:"is_refresh"`
	Exp       int64  `json:"exp"`
}

func scanProcessForToken(pid uint32, expectedPID int64) (string, error) {
	hProc, _, _ := procOpenProcess.Call(
		uintptr(PROCESS_VM_READ|PROCESS_QUERY_INFORMATION),
		0,
		uintptr(pid),
	)
	if hProc == 0 {
		return "", fmt.Errorf("не удалось открыть процесс %d", pid)
	}
	defer procCloseHandle.Call(hProc)

	var mbi MEMORY_BASIC_INFORMATION
	mbiSize := unsafe.Sizeof(mbi)
	var addr uintptr = 0

	var bestToken string
	var bestExp int64
	bestIsRefresh := false

	for {
		r, _, _ := procVirtualQueryEx.Call(hProc, addr, uintptr(unsafe.Pointer(&mbi)), mbiSize)
		if r == 0 {
			break
		}

		if mbi.State == MEM_COMMIT && (mbi.Protect == PAGE_READWRITE || mbi.Protect == PAGE_READONLY) {
			size := mbi.RegionSize
			if size > 0 && size < 40*1024*1024 {
				buffer := make([]byte, size)
				var bytesRead uintptr
				procReadProcessMemory.Call(
					hProc,
					mbi.BaseAddress,
					uintptr(unsafe.Pointer(&buffer[0])),
					size,
					uintptr(unsafe.Pointer(&bytesRead)),
				)

				if bytesRead > 0 {
					matches := jwtPattern.FindAll(buffer[:bytesRead], -1)
					for _, m := range matches {
						s := string(m)
						if len(s) > 300 {
							info, ok := parseWBToken(s, expectedPID)
							if ok {
								// Приоритет: токен с is_refresh=true и максимальным сроком действия (exp)
								if info.IsRefresh && !bestIsRefresh {
									bestIsRefresh = true
									bestExp = info.Exp
									bestToken = s
								} else if info.IsRefresh == bestIsRefresh {
									if info.Exp > bestExp {
										bestExp = info.Exp
										bestToken = s
									}
								}
							}
						}
					}
				}
			}
		}

		addr += mbi.RegionSize
		if addr >= 0x7FFFFFFFFFFF || addr == 0 {
			break
		}
	}

	if bestToken != "" {
		log.Printf("[AutoToken] ✅ Автоматически извлечен x-token из памяти WB_PVZ.exe (PID %d, is_refresh=%v, exp=%d)\n", pid, bestIsRefresh, bestExp)
		return bestToken, nil
	}

	return "", fmt.Errorf("токен не найден в процессе %d", pid)
}

func parseWBToken(token string, expectedPID int64) (*WBTokenInfo, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, false
	}
	payloadB64 := parts[1]
	rem := len(payloadB64) % 4
	if rem > 0 {
		payloadB64 += strings.Repeat("=", 4-rem)
	}

	raw, err := base64.URLEncoding.DecodeString(payloadB64)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, false
		}
	}

	var data WBTokenInfo
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, false
	}

	// Токен должен содержать sid и pid
	if data.SID == "" || data.PID <= 0 {
		return nil, false
	}

	// Если передан expectedPID, проверяем совпадение
	if expectedPID > 0 && data.PID != expectedPID {
		return nil, false
	}

	data.Token = token
	return &data, true
}
