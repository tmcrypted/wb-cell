package scanner

import (
	"log"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
	"wb_stickers/pkg/config"
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	procSetWindowsHookEx  = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHook = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx    = user32.NewProc("CallNextHookEx")
	procGetMessage        = user32.NewProc("GetMessageW")
	procGetKeyState       = user32.NewProc("GetKeyState")
	procKeybdEvent        = user32.NewProc("keybd_event")
)

const (
	WH_KEYBOARD_LL    = 13
	WM_KEYDOWN        = 0x0100
	WM_KEYUP          = 0x0101
	WM_SYSKEYDOWN     = 0x0104
	WM_SYSKEYUP       = 0x0105
	VK_SHIFT          = 0x10
	VK_CONTROL        = 0x11
	VK_BACK           = 0x08
	VK_CAPITAL        = 0x14
	VK_LSHIFT         = 0xA0
	VK_RSHIFT         = 0xA1
	KEYEVENTF_KEYUP   = 0x0002
	RangeTimeoutSec   = 20
	CancelBarcodeCode = "25825"
)

var (
	shiftPressed bool
	shiftMu      sync.RWMutex
)

type KBDLLHOOKSTRUCT struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type ScannerListener struct {
	onScan              func(barcode string)
	onRangeActivated    func(rng config.CellRange)
	onRangeCancelled    func(reason string)
	onItemScanInRange   func(barcode string, rng config.CellRange)
	ranges              []config.CellRange
	activeRange         *config.CellRange
	rangeTimeoutTimer   *time.Timer
	buffer              strings.Builder
	lastCharTime        time.Time
	mu                  sync.Mutex
	hookHandle          uintptr
	silenceTimer        *time.Timer
}

var globalListener *ScannerListener

func NewScannerListener(onScan func(barcode string)) *ScannerListener {
	l := &ScannerListener{
		onScan: onScan,
	}
	globalListener = l
	return l
}

func (l *ScannerListener) SetRangeConfig(ranges []config.CellRange) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ranges = ranges
}

func (l *ScannerListener) SetCallbacks(
	onRangeActivated func(rng config.CellRange),
	onRangeCancelled func(reason string),
	onItemScanInRange func(barcode string, rng config.CellRange),
) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onRangeActivated = onRangeActivated
	l.onRangeCancelled = onRangeCancelled
	l.onItemScanInRange = onItemScanInRange
}

func (l *ScannerListener) GetActiveRange() *config.CellRange {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.activeRange == nil {
		return nil
	}
	cpy := *l.activeRange
	return &cpy
}

// ActivateRange переводит сканер в режим диапазона (по коду, например "600_699" или вызову из UI)
func (l *ScannerListener) ActivateRange(code string) (*config.CellRange, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	normCode := normalizeCode(code)
	for _, r := range l.ranges {
		if normalizeCode(r.Code) == normCode {
			l.activeRange = &r
			if l.rangeTimeoutTimer != nil {
				l.rangeTimeoutTimer.Stop()
			}
			l.rangeTimeoutTimer = time.AfterFunc(RangeTimeoutSec*time.Second, func() {
				l.CancelRange("timeout")
			})
			cb := l.onRangeActivated
			go func() {
				if cb != nil {
					cb(r)
				}
			}()
			return &r, true
		}
	}
	return nil, false
}

// CancelRange отменяет текущий режим диапазона
func (l *ScannerListener) CancelRange(reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.rangeTimeoutTimer != nil {
		l.rangeTimeoutTimer.Stop()
		l.rangeTimeoutTimer = nil
	}
	if l.activeRange == nil {
		return
	}
	l.activeRange = nil
	cb := l.onRangeCancelled
	go func() {
		if cb != nil {
			cb(reason)
		}
	}()
}

func (l *ScannerListener) Start() {
	go l.run()
}

func (l *ScannerListener) Stop() {
	if l.hookHandle != 0 {
		procUnhookWindowsHook.Call(l.hookHandle)
		l.hookHandle = 0
	}
}

func hookCallback(nCode int, wParam uintptr, lParam *KBDLLHOOKSTRUCT) uintptr {
	if nCode >= 0 && lParam != nil {
		vk := lParam.VkCode
		isDown := (wParam == WM_KEYDOWN || wParam == WM_SYSKEYDOWN)

		if vk == VK_SHIFT || vk == VK_LSHIFT || vk == VK_RSHIFT {
			shiftMu.Lock()
			shiftPressed = isDown
			shiftMu.Unlock()
		}

		if isDown && globalListener != nil {
			suppress := globalListener.handleKey(vk)
			if suppress {
				return 1 // Подавляем нажатие клавиши — окно WB PVZ ничего не получит!
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(lParam)))
	return r
}

func (l *ScannerListener) handleKey(vkCode uint32) bool {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	inRangeMode := (l.activeRange != nil)

	// Если прошло больше 350 мс между нажатиями — сбрасываем буфер (ручной ввод человека)
	if !l.lastCharTime.IsZero() && now.Sub(l.lastCharTime) > 350*time.Millisecond {
		l.buffer.Reset()
	}

	// Enter (13) или Tab (9)
	if vkCode == 13 || vkCode == 9 {
		if l.silenceTimer != nil {
			l.silenceTimer.Stop()
		}
		barcode := strings.TrimSpace(l.buffer.String())
		l.buffer.Reset()
		l.lastCharTime = time.Time{}

		if len(barcode) >= 4 {
			go l.processBarcode(barcode, inRangeMode)
		}
		return inRangeMode
	}

	ch := vkToChar(vkCode)
	if ch != 0 {
		l.buffer.WriteRune(ch)
		l.lastCharTime = now

		// Таймер на случай, если сканер не посылает Enter/Tab в конце штрихкода:
		if l.silenceTimer != nil {
			l.silenceTimer.Stop()
		}
		l.silenceTimer = time.AfterFunc(200*time.Millisecond, func() {
			l.mu.Lock()
			barcode := strings.TrimSpace(l.buffer.String())
			l.buffer.Reset()
			l.lastCharTime = time.Time{}
			inMode := (l.activeRange != nil)
			l.mu.Unlock()

			if len(barcode) >= 4 {
				go l.processBarcode(barcode, inMode)
			}
		})
	}

	// Если активен режим диапазона, подавляем все символы от сканера
	return inRangeMode
}

func (l *ScannerListener) processBarcode(barcode string, wasInRangeMode bool) {
	// Если сканер прислал 9 символов, начинающихся с '8' (когда Shift+8 не сработал на сканере), превращаем в '*'
	if len(barcode) == 9 && barcode[0] == '8' {
		barcode = "*" + barcode[1:]
	}
	norm := normalizeCode(barcode)

	// 1. Проверяем код отмены "25825"
	if norm == CancelBarcodeCode {
		log.Printf("[ScannerHook] 🛑 Отсканирован служебный код отмены: %s\n", barcode)
		clearActiveInputField()
		l.CancelRange("manual")
		return
	}

	// 2. Проверяем, не является ли это кодом диапазона (например, "600_699" или "600-699")
	l.mu.Lock()
	var matchedRange *config.CellRange
	for _, r := range l.ranges {
		if normalizeCode(r.Code) == norm {
			cpy := r
			matchedRange = &cpy
			break
		}
	}
	l.mu.Unlock()

	if matchedRange != nil {
		log.Printf("[ScannerHook] ⚡ Отсканирован код активации диапазона: %s (%s)\n", barcode, matchedRange.Name)
		// Очищаем строку ввода в активном окне WB PVZ, чтобы там не висел код "600_699"
		clearActiveInputField()
		l.ActivateRange(matchedRange.Code)
		return
	}

	// 3. Если сканирование произошло внутри режима диапазона
	l.mu.Lock()
	activeRng := l.activeRange
	if activeRng != nil {
		// Сбрасываем режим диапазона (он однократный для одного товара)
		rngCopy := *activeRng
		l.activeRange = nil
		if l.rangeTimeoutTimer != nil {
			l.rangeTimeoutTimer.Stop()
			l.rangeTimeoutTimer = nil
		}
		l.mu.Unlock()

		log.Printf("[ScannerHook] 📦 Товар [%s] перехвачен для спец-диапазона %s [%d..%d]\n",
			barcode, rngCopy.Name, rngCopy.MinCell, rngCopy.MaxCell)

		if l.onItemScanInRange != nil {
			l.onItemScanInRange(barcode, rngCopy)
		}
		return
	}
	l.mu.Unlock()

	// 4. Обычный режим (не диапазон): передаем в стандартный обработчик (если нужен)
	log.Printf("[ScannerHook] 🎯 Перехвачен скан со сканера: %s\n", barcode)
	if l.onScan != nil {
		l.onScan(barcode)
	}
}

func normalizeCode(code string) string {
	s := strings.TrimSpace(code)
	s = strings.ReplaceAll(s, "-", "_")
	return strings.ToLower(s)
}

// clearActiveInputField стирает текст в текущем фокусном поле ввода Windows (Ctrl+A -> Backspace)
func clearActiveInputField() {
	go func() {
		time.Sleep(30 * time.Millisecond)
		// Нажимаем Ctrl+A
		procKeybdEvent.Call(uintptr(VK_CONTROL), 0, 0, 0)
		procKeybdEvent.Call(uintptr(0x41), 0, 0, 0) // 'A'
		procKeybdEvent.Call(uintptr(0x41), 0, uintptr(KEYEVENTF_KEYUP), 0)
		procKeybdEvent.Call(uintptr(VK_CONTROL), 0, uintptr(KEYEVENTF_KEYUP), 0)

		time.Sleep(20 * time.Millisecond)

		// Нажимаем Backspace
		procKeybdEvent.Call(uintptr(VK_BACK), 0, 0, 0)
		procKeybdEvent.Call(uintptr(VK_BACK), 0, uintptr(KEYEVENTF_KEYUP), 0)
	}()
}

var (
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
)

func isShiftPressed() bool {
	shiftMu.RLock()
	st := shiftPressed
	shiftMu.RUnlock()
	if st {
		return true
	}
	res, _, _ := procGetAsyncKeyState.Call(uintptr(VK_SHIFT))
	return (int16(res) & -0x8000) != 0
}

func isCapsLockOn() bool {
	res, _, _ := procGetKeyState.Call(uintptr(VK_CAPITAL))
	return (res & 0x0001) != 0
}

func vkToChar(vk uint32) rune {
	shift := isShiftPressed()

	// Цифры 0-9 на основной клавиатуре
	if vk >= 0x30 && vk <= 0x39 {
		if shift {
			if vk == 0x38 { // Shift+8 -> '*'
				return '*'
			}
			return 0
		}
		return rune(vk)
	}

	// Цифры на Numpad
	if vk >= 0x60 && vk <= 0x69 {
		return rune(vk - 0x60 + 0x30)
	}

	// Numpad '*'
	if vk == 0x6A {
		return '*'
	}

	// Numpad '+' (VK_ADD)
	if vk == 0x6B {
		return '+'
	}

	// Numpad '-' (VK_SUBTRACT)
	if vk == 0x6D {
		return '-'
	}

	// Numpad '.' (VK_DECIMAL)
	if vk == 0x6E {
		return '.'
	}

	// Numpad '/' (VK_DIVIDE)
	if vk == 0x6F {
		return '/'
	}

	// Латинские буквы A-Z
	if vk >= 0x41 && vk <= 0x5A {
		caps := isCapsLockOn()
		upper := shift != caps
		if upper {
			return rune(vk)
		}
		return rune(vk + 32)
	}

	// Плюс / Равно (0xBB = VK_OEM_PLUS)
	if vk == 0xBB {
		if shift {
			return '+'
		}
		return '='
	}

	// Слэш / Вопросительный знак (0xBF = VK_OEM_2)
	if vk == 0xBF {
		if shift {
			return '?'
		}
		return '/'
	}

	// Дефис / Минус / Подчеркивание (0xBD = VK_OEM_MINUS)
	if vk == 0xBD {
		if shift {
			return '_'
		}
		return '-'
	}

	// Точка (0xBE = VK_OEM_PERIOD)
	if vk == 0xBE {
		if shift {
			return '>'
		}
		return '.'
	}

	// Запятая (0xBC = VK_OEM_COMMA)
	if vk == 0xBC {
		if shift {
			return '<'
		}
		return ','
	}

	return 0
}

func (l *ScannerListener) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hookProc := syscall.NewCallback(hookCallback)
	hHook, _, err := procSetWindowsHookEx.Call(
		uintptr(WH_KEYBOARD_LL),
		hookProc,
		0,
		0,
	)
	if hHook == 0 {
		log.Printf("[ScannerHook] ❌ Ошибка установки хука клавиатуры: %v\n", err)
		return
	}
	l.hookHandle = hHook
	log.Println("[ScannerHook] ✅ Слушатель сканера ШК активен (поддерживает спец-диапазоны ячеек)")

	var msg struct {
		Hwnd    uintptr
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
	}

	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
	}
}
