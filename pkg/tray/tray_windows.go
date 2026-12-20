package tray

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	shell32                      = syscall.NewLazyDLL("shell32.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procLoadIconW                = user32.NewProc("LoadIconW")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy        = 0x0002
	wmCommand        = 0x0111
	wmUser           = 0x0400
	wmTrayCallback   = wmUser + 42
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmContextMenu    = 0x007B
	nimAdd           = 0x00000000
	nimModify        = 0x00000001
	nimDelete        = 0x00000002
	nifMessage       = 0x00000001
	nifIcon          = 0x00000002
	nifTip           = 0x00000004
	nifInfo          = 0x00000010
	niifInfo         = 0x00000001
	mfString         = 0x00000000
	mfSeparator      = 0x00000800
	mfChecked        = 0x00000008
	mfUnchecked      = 0x00000000
	tpmRightButton   = 0x0002
	tpmBottomAlign   = 0x0020
	tpmReturnCmd     = 0x0100
	idiApplication   = 32512
	cmdOpenUI        = 1001
	cmdToggleAuto    = 1002
	cmdTestPrint     = 1003
	cmdToggleStartup = 1004
	cmdExit          = 1005
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type point struct {
	X int32
	Y int32
}

type msgStruct struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// Callbacks задает действия для пунктов меню системного трея Windows.
type Callbacks struct {
	OnOpenUI        func()
	OnToggleAuto    func()
	OnTestPrint     func()
	OnToggleStartup func()
	OnExit          func()
	IsAutoPrint     func() bool
	IsStartup       func() bool
}

type Tray struct {
	cb    Callbacks
	hwnd  uintptr
	hIcon uintptr
	mu    sync.Mutex
}

var activeTray *Tray

// GenerateIconPNG рисует аккуратную фиолетовую иконку приложения (32x32 PNG) для трея и favicon.
func GenerateIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	// Фон: фиолетовый градиент в стиле WB со скругленными углами
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// Скругление углов (радиус 7px)
			inCorner := false
			dx, dy := 0, 0
			if x < 7 && y < 7 {
				dx, dy = 7-x, 7-y
				inCorner = true
			} else if x >= size-7 && y < 7 {
				dx, dy = x-(size-8), 7-y
				inCorner = true
			} else if x < 7 && y >= size-7 {
				dx, dy = 7-x, y-(size-8)
				inCorner = true
			} else if x >= size-7 && y >= size-7 {
				dx, dy = x-(size-8), y-(size-8)
				inCorner = true
			}
			if inCorner && dx*dx+dy*dy > 49 {
				continue
			}

			// Градиент от #cb11ab к #5b148c
			t := float64(x+y) / float64(2*size)
			r := uint8(203*(1-t) + 91*t)
			g := uint8(17*(1-t) + 20*t)
			b := uint8(171*(1-t) + 140*t)
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}

	// Белая карточка-стикер по центру
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	purpleDark := color.NRGBA{R: 112, G: 18, B: 148, A: 255}

	for y := 7; y <= 24; y++ {
		for x := 5; x <= 26; x++ {
			// Легкое скругление у самой этикетки
			if (x == 5 || x == 26) && (y == 7 || y == 24) {
				continue
			}
			img.SetNRGBA(x, y, white)
		}
	}

	// Крупная стилизованная цифра/метка на стикере (две жирные полоски + нижний штрих)
	for y := 10; y <= 17; y++ {
		for x := 9; x <= 14; x++ {
			if y >= 12 && y <= 15 && x >= 11 && x <= 12 {
				continue
			}
			img.SetNRGBA(x, y, purpleDark)
		}
		for x := 17; x <= 22; x++ {
			if y >= 12 && y <= 15 && x >= 19 && x <= 20 {
				continue
			}
			img.SetNRGBA(x, y, purpleDark)
		}
	}
	// Нижняя строка (дата/время)
	for x := 9; x <= 22; x++ {
		img.SetNRGBA(x, 20, purpleDark)
		img.SetNRGBA(x, 21, purpleDark)
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func createTrayHIcon() uintptr {
	pngBytes := GenerateIconPNG()
	if len(pngBytes) > 0 {
		// Windows Vista/7/10/11 поддерживает PNG-иконки напрямую в CreateIconFromResourceEx
		hIcon, _, _ := procCreateIconFromResourceEx.Call(
			uintptr(unsafe.Pointer(&pngBytes[0])),
			uintptr(len(pngBytes)),
			1,          // TRUE = icon
			0x00030000, // ver 3.0
			32,
			32,
			0,
		)
		if hIcon != 0 {
			return hIcon
		}
	}
	hIcon, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	return hIcon
}

// Start запускает иконку в системном трее Windows в отдельной горутине (с привязкой к OS-потоку).
func Start(cb Callbacks) *Tray {
	t := &Tray{cb: cb}
	activeTray = t
	go t.runLoop()
	return t
}

// Stop корректно убирает иконку из трея и завершает цикл сообщений.
func (t *Tray) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
}

// ShowBalloon показывает системное уведомление Windows из трея (работает на Win 10 и Win 11).
func (t *Tray) ShowBalloon(title, message string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	hwnd := t.hwnd
	hIcon := t.hIcon
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifInfo | nifIcon
	nid.HIcon = hIcon
	nid.DwInfoFlags = niifInfo
	copyUTF16(nid.SzInfoTitle[:], title)
	copyUTF16(nid.SzInfo[:], message)

	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	maxLen := len(dst) - 1
	if len(u) > maxLen {
		u = u[:maxLen]
	}
	copy(dst, u)
	dst[len(u)] = 0
}

func (t *Tray) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("WBStickersTrayWindowClass")
	winTitle, _ := syscall.UTF16PtrFromString("WB ПВЗ Стикеры")

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(trayWndProc),
		HInstance:     hInst,
		LpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		log.Printf("[Tray] Не удалось создать окно трея: %v\n", err)
		return
	}

	hIcon := createTrayHIcon()

	t.mu.Lock()
	t.hwnd = hwnd
	t.hIcon = hIcon
	t.mu.Unlock()

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayCallback
	nid.HIcon = hIcon
	copyUTF16(nid.SzTip[:], "WB ПВЗ — Печать стикеров (нажмите, чтобы открыть)")

	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))

	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	if hIcon != 0 {
		procDestroyIcon.Call(hIcon)
	}
}

func (t *Tray) showContextMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	appendItem := func(flags uintptr, id uintptr, text string) {
		var ptr uintptr
		if text != "" {
			u, _ := syscall.UTF16PtrFromString(text)
			ptr = uintptr(unsafe.Pointer(u))
		}
		procAppendMenuW.Call(hMenu, flags, id, ptr)
	}

	autoFlags := uintptr(mfString | mfUnchecked)
	if t.cb.IsAutoPrint != nil && t.cb.IsAutoPrint() {
		autoFlags = uintptr(mfString | mfChecked)
	}

	startupFlags := uintptr(mfString | mfUnchecked)
	if t.cb.IsStartup != nil && t.cb.IsStartup() {
		startupFlags = uintptr(mfString | mfChecked)
	}

	appendItem(mfString, cmdOpenUI, "Открыть панель управления")
	appendItem(mfSeparator, 0, "")
	appendItem(autoFlags, cmdToggleAuto, "Автопечать при приемке")
	appendItem(mfString, cmdTestPrint, "Пробная печать этикетки")
	appendItem(startupFlags, cmdToggleStartup, "Автозагрузка с Windows")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdExit, "Выход из агента")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)

	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		hwnd,
		0,
	)

	switch cmd {
	case cmdOpenUI:
		if t.cb.OnOpenUI != nil {
			go t.cb.OnOpenUI()
		}
	case cmdToggleAuto:
		if t.cb.OnToggleAuto != nil {
			go t.cb.OnToggleAuto()
		}
	case cmdTestPrint:
		if t.cb.OnTestPrint != nil {
			go t.cb.OnTestPrint()
		}
	case cmdToggleStartup:
		if t.cb.OnToggleStartup != nil {
			go t.cb.OnToggleStartup()
		}
	case cmdExit:
		if t.cb.OnExit != nil {
			go t.cb.OnExit()
		}
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTrayCallback:
		ev := uint32(lParam & 0xFFFF)
		switch ev {
		case wmLButtonUp, wmLButtonDblClk:
			if activeTray != nil && activeTray.cb.OnOpenUI != nil {
				go activeTray.cb.OnOpenUI()
			}
		case wmRButtonUp, wmContextMenu:
			if activeTray != nil {
				activeTray.showContextMenu(hwnd)
			}
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
