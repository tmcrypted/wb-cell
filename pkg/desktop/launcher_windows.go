package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
	"wb_stickers/pkg/config"
)

var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex = kernel32.NewProc("CreateMutexW")
	procCloseHandle = kernel32.NewProc("CloseHandle")
)

const (
	errorAlreadyExists = 183
	mutexName          = `Local\WBStickersAgent_SingleInstance_v2`
)

// InstanceLock удерживает системный мьютекс единственного экземпляра.
type InstanceLock struct {
	handle uintptr
}

// AcquireSingleInstance гарантирует, что запущен только один экземпляр агента.
// Если агент уже работает, возвращает (nil, false).
func AcquireSingleInstance() (*InstanceLock, bool) {
	namePtr, err := syscall.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, true
	}
	h, _, lastErr := procCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if h == 0 {
		return nil, true
	}
	if errno, ok := lastErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		procCloseHandle.Call(h)
		return nil, false
	}
	return &InstanceLock{handle: h}, true
}

// Release освобождает мьютекс при выходе.
func (l *InstanceLock) Release() {
	if l != nil && l.handle != 0 {
		procCloseHandle.Call(l.handle)
		l.handle = 0
	}
}

// SaveActivePort сохраняет текущий порт веб-сервера, чтобы повторный запуск exe мог открыть окно уже работающего агента.
func SaveActivePort(port int) {
	p := filepath.Join(config.GetDataDir(), ".agent_port")
	_ = os.WriteFile(p, []byte(strconv.Itoa(port)), 0644)
}

// ReadActivePort читает порт уже запущенного экземпляра агента.
func ReadActivePort() int {
	p := filepath.Join(config.GetDataDir(), ".agent_port")
	data, err := os.ReadFile(p)
	if err != nil {
		return 18888
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || port <= 0 {
		return 18888
	}
	return port
}

// findChromiumAppExe ищет Microsoft Edge (есть на всех Windows 10 и Windows 11) или Google Chrome
// для открытия интерфейса в виде чистого нативного окна приложения (--app=...), без вкладок и адресной строки.
func findChromiumAppExe() string {
	programFiles := os.Getenv("ProgramFiles")
	programFilesX86 := os.Getenv("ProgramFiles(x86)")
	localAppData := os.Getenv("LOCALAPPDATA")

	candidates := []string{
		filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
	}

	for _, c := range candidates {
		if c != "" {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	return ""
}

// OpenAppWindow открывает панель управления в виде красивого десктопного окна (без консоли и адресной строки).
// Если Edge/Chrome не найдены, открывает в браузере по умолчанию.
func OpenAppWindow(url string) {
	if browserExe := findChromiumAppExe(); browserExe != "" {
		profileDir := filepath.Join(config.GetDataDir(), "ui_profile")
		_ = os.MkdirAll(profileDir, 0755)

		cmd := exec.Command(
			browserExe,
			fmt.Sprintf("--app=%s", url),
			fmt.Sprintf("--user-data-dir=%s", profileDir),
			"--window-size=1180,820",
			"--no-first-run",
			"--no-default-browser-check",
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow: true,
		}
		if err := cmd.Start(); err == nil {
			return
		}
	}

	// Резервный вариант — системный браузер по умолчанию
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
	_ = cmd.Start()
}
