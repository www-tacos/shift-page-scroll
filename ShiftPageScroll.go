package main

import (
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	WH_KEYBOARD_LL = 13

	WM_KEYDOWN    = 0x0100
	WM_KEYUP      = 0x0101
	WM_SYSKEYDOWN = 0x0104
	WM_SYSKEYUP   = 0x0105

	VK_SHIFT  = 0x10
	VK_PRIOR  = 0x21 // PageUp
	VK_NEXT   = 0x22 // PageDown
	VK_LSHIFT = 0xA0
	VK_RSHIFT = 0xA1

	LLKHF_INJECTED = 0x10 // SendInput 等で注入されたイベント

	INPUT_MOUSE    = 0
	INPUT_KEYBOARD = 1

	KEYEVENTF_KEYUP     = 0x0002
	MOUSEEVENTF_WHEEL   = 0x0800
	WHEEL_DELTA         = 120
	scrollInterval      = 80 * time.Millisecond
	WM_QUIT             = 0x0012
	inputStructSizeByte = 40 // 64bit版の sizeof(INPUT)

	// タスクトレイ関連
	WM_DESTROY   = 0x0002
	WM_LBUTTONUP = 0x0202
	WM_RBUTTONUP = 0x0205
	WM_APP       = 0x8000
	WM_TRAYICON  = WM_APP + 1
	WM_NULL      = 0x0000

	NIM_ADD     = 0
	NIM_DELETE  = 2
	NIF_MESSAGE = 0x01
	NIF_ICON    = 0x02
	NIF_TIP     = 0x04

	MF_STRING    = 0x0000
	MF_GRAYED    = 0x0001
	MF_SEPARATOR = 0x0800

	TPM_RIGHTBUTTON = 0x0002
	TPM_BOTTOMALIGN = 0x0020
	TPM_RETURNCMD   = 0x0100

	IDM_EXIT   = 1
	IDM_TOGGLE = 2

	MF_CHECKED = 0x0008
	NIM_MODIFY = 1

	ERROR_ALREADY_EXISTS = 183

	appName    = "ShiftPageScroll"
	trayTipOn  = appName + " - Shift+PgUp/PgDn スクロール(動作中)"
	trayTipOff = appName + " - Shift+PgUp/PgDn スクロール(一時停止中)"
	className  = appName + "Tray"
	mutexName  = appName + "_SingleInstance"
)

type WNDCLASSEX struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type NOTIFYICONDATA struct {
	Size             uint32
	Hwnd             uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tip              [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	TimeoutOrVersion uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUIDItem         GUID
	BalloonIcon      uintptr
}

type ICONINFO struct {
	IsIcon   int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type KBDLLHOOKSTRUCT struct {
	VkCode    uint32
	ScanCode  uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type POINT struct {
	X int32
	Y int32
}

type MSG struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       POINT
	LPrivate uint32
}

// INPUT は Win32 の INPUT 構造体(64bit)。
// 共用体部分は、キーボード/マウスのどちらでも使えるよう汎用フィールドで表す。
//
//	マウス:     A=dx, B=dy, C=mouseData, D=dwFlags
//	キーボード: A=wVk(下位16bit)|wScan(上位16bit), B=dwFlags
type INPUT struct {
	Type      uint32
	_         uint32
	A         uint32
	B         uint32
	C         uint32
	D         uint32
	E         uint32 // time
	_         uint32
	ExtraInfo uintptr
}

func keyInput(vk uint16, flags uint32) INPUT {
	return INPUT{Type: INPUT_KEYBOARD, A: uint32(vk), B: flags}
}

func wheelInput(delta int32) INPUT {
	return INPUT{Type: INPUT_MOUSE, C: uint32(delta), D: MOUSEEVENTF_WHEEL}
}

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	setHook    = user32.NewProc("SetWindowsHookExW")
	callNext   = user32.NewProc("CallNextHookEx")
	unhook     = user32.NewProc("UnhookWindowsHookEx")
	getMessage = user32.NewProc("GetMessageW")
	sendInput  = user32.NewProc("SendInput")

	registerClass      = user32.NewProc("RegisterClassExW")
	createWindow       = user32.NewProc("CreateWindowExW")
	defWindowProc      = user32.NewProc("DefWindowProcW")
	destroyWindow      = user32.NewProc("DestroyWindow")
	postQuitMessage    = user32.NewProc("PostQuitMessage")
	translateMessage   = user32.NewProc("TranslateMessage")
	dispatchMessage    = user32.NewProc("DispatchMessageW")
	registerWinMsg     = user32.NewProc("RegisterWindowMessageW")
	createPopupMenu    = user32.NewProc("CreatePopupMenu")
	appendMenu         = user32.NewProc("AppendMenuW")
	trackPopupMenu     = user32.NewProc("TrackPopupMenu")
	destroyMenu        = user32.NewProc("DestroyMenu")
	getCursorPos       = user32.NewProc("GetCursorPos")
	setForegroundWnd   = user32.NewProc("SetForegroundWindow")
	postMessage        = user32.NewProc("PostMessageW")
	createIconIndirect = user32.NewProc("CreateIconIndirect")
	destroyIcon        = user32.NewProc("DestroyIcon")

	gdi32        = syscall.NewLazyDLL("gdi32.dll")
	createBitmap = gdi32.NewProc("CreateBitmap")
	deleteObject = gdi32.NewProc("DeleteObject")
	shell32      = syscall.NewLazyDLL("shell32.dll")
	shellNotify  = shell32.NewProc("Shell_NotifyIconW")

	getModuleHandle = kernel32.NewProc("GetModuleHandleW")
	createMutex     = kernel32.NewProc("CreateMutexW")

	hook uintptr

	trayHwnd       uintptr
	trayIcon       uintptr
	taskbarCreated uint32

	mu         sync.Mutex
	up         bool   // Shift+PageUp が押されている
	down       bool   // Shift+PageDown が押されている
	lshiftDown bool   // 物理的な左Shiftの状態
	rshiftDown bool   // 物理的な右Shiftの状態
	enabled    = true // スクロール機能の有効/無効(トレイメニューで切替)
)

func shiftHeld() bool {
	return lshiftDown || rshiftDown
}

func keyboardProc(nCode, wParam, lParam uintptr) uintptr {
	if int32(nCode) < 0 {
		r, _, _ := callNext.Call(hook, nCode, wParam, lParam)
		return r
	}

	msg := uint32(wParam)
	key := (*KBDLLHOOKSTRUCT)(unsafe.Pointer(lParam))
	vk := key.VkCode

	// 自分が注入したイベントは処理せずそのまま通す
	if key.Flags&LLKHF_INJECTED != 0 {
		r, _, _ := callNext.Call(hook, nCode, wParam, lParam)
		return r
	}

	isDown := msg == WM_KEYDOWN || msg == WM_SYSKEYDOWN
	isUp := msg == WM_KEYUP || msg == WM_SYSKEYUP

	mu.Lock()
	defer mu.Unlock()

	switch vk {
	case VK_LSHIFT:
		lshiftDown = isDown
	case VK_RSHIFT:
		rshiftDown = isDown

	case VK_PRIOR: // PageUp
		if enabled && isDown && shiftHeld() {
			up = true
			return 1
		}
		if isUp && up {
			up = false
			return 1
		}

	case VK_NEXT: // PageDown
		if enabled && isDown && shiftHeld() {
			down = true
			return 1
		}
		if isUp && down {
			down = false
			return 1
		}
	}

	r, _, _ := callNext.Call(hook, nCode, wParam, lParam)
	return r
}

func send(inputs []INPUT) {
	sendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		inputStructSizeByte,
	)
}

// scrollWheel は Shift を一時的に解除した状態でホイールを1回送る。
// Shift+ホイールは横スクロール扱いになるため。
// 注意: SendInput はフックを経由するので、mu を保持したまま呼んではいけない。
func scrollWheel(delta int32) {
	mu.Lock()
	l, r := lshiftDown, rshiftDown
	mu.Unlock()

	inputs := []INPUT{}
	if l {
		inputs = append(inputs, keyInput(VK_LSHIFT, KEYEVENTF_KEYUP))
	}
	if r {
		inputs = append(inputs, keyInput(VK_RSHIFT, KEYEVENTF_KEYUP))
	}
	inputs = append(inputs, wheelInput(delta))
	if l {
		inputs = append(inputs, keyInput(VK_LSHIFT, 0))
	}
	if r {
		inputs = append(inputs, keyInput(VK_RSHIFT, 0))
	}
	send(inputs)

	// 送信中にユーザーがShiftを離していたら、再押下したShiftが残らないよう解除する
	mu.Lock()
	l2, r2 := lshiftDown, rshiftDown
	mu.Unlock()

	fix := []INPUT{}
	if l && !l2 {
		fix = append(fix, keyInput(VK_LSHIFT, KEYEVENTF_KEYUP))
	}
	if r && !r2 {
		fix = append(fix, keyInput(VK_RSHIFT, KEYEVENTF_KEYUP))
	}
	if len(fix) > 0 {
		send(fix)
	}
}

// makeIcon は 32x32 の簡易アイコン(青地に白の上下三角)を生成する。
func makeIcon(on bool) uintptr {
	const size = 32
	pixels := make([]byte, size*size*4) // BGRA

	bgB, bgG, bgR := byte(0xF9), byte(0x7F), byte(0x2D) // 青(BGR)
	if !on {
		bgB, bgG, bgR = 0x9E, 0x9E, 0x9E // 一時停止中は灰色
	}

	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	inTriangle := func(x, y int) bool {
		var half int
		switch {
		case y >= 5 && y <= 14: // 上向き三角
			half = (y - 5) * 8 / 9
		case y >= 18 && y <= 27: // 下向き三角
			half = (27 - y) * 8 / 9
		default:
			return false
		}
		return x >= 16-half-1 && x <= 16+half
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := x - clamp(x, 7, 24)
			dy := y - clamp(y, 7, 24)
			if dx*dx+dy*dy > 36 {
				continue // 角丸の外側は透明
			}
			i := (y*size + x) * 4
			if inTriangle(x, y) {
				pixels[i], pixels[i+1], pixels[i+2] = 0xFF, 0xFF, 0xFF
			} else {
				pixels[i], pixels[i+1], pixels[i+2] = bgB, bgG, bgR
			}
			pixels[i+3] = 0xFF
		}
	}

	mask := make([]byte, size*size/8) // 全て0(アルファ値を優先して使われる)

	hbmColor, _, _ := createBitmap.Call(size, size, 1, 32, uintptr(unsafe.Pointer(&pixels[0])))
	hbmMask, _, _ := createBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&mask[0])))

	info := ICONINFO{IsIcon: 1, HbmMask: hbmMask, HbmColor: hbmColor}
	icon, _, _ := createIconIndirect.Call(uintptr(unsafe.Pointer(&info)))

	deleteObject.Call(hbmColor)
	deleteObject.Call(hbmMask)
	return icon
}

func trayData() NOTIFYICONDATA {
	nid := NOTIFYICONDATA{
		Hwnd:            trayHwnd,
		ID:              1,
		Flags:           NIF_MESSAGE | NIF_ICON | NIF_TIP,
		CallbackMessage: WM_TRAYICON,
		Icon:            trayIcon,
	}
	nid.Size = uint32(unsafe.Sizeof(nid))
	tipText := trayTipOn
	if !enabled {
		tipText = trayTipOff
	}
	tip, _ := syscall.UTF16FromString(tipText)
	copy(nid.Tip[:], tip)
	return nid
}

func addTrayIcon() {
	nid := trayData()
	shellNotify.Call(NIM_ADD, uintptr(unsafe.Pointer(&nid)))
}

func removeTrayIcon() {
	nid := trayData()
	shellNotify.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := createPopupMenu.Call()
	defer destroyMenu.Call(menu)

	toggle, _ := syscall.UTF16PtrFromString("スクロール有効")
	exit, _ := syscall.UTF16PtrFromString("終了")
	toggleFlags := uintptr(MF_STRING)
	if enabled {
		toggleFlags |= MF_CHECKED
	}
	appendMenu.Call(menu, toggleFlags, IDM_TOGGLE, uintptr(unsafe.Pointer(toggle)))
	appendMenu.Call(menu, MF_SEPARATOR, 0, 0)
	appendMenu.Call(menu, MF_STRING, IDM_EXIT, uintptr(unsafe.Pointer(exit)))

	var pt POINT
	getCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// メニュー外クリックで閉じるために前面化が必要
	setForegroundWnd.Call(hwnd)
	cmd, _, _ := trackPopupMenu.Call(
		menu,
		TPM_RIGHTBUTTON|TPM_BOTTOMALIGN|TPM_RETURNCMD,
		uintptr(pt.X), uintptr(pt.Y),
		0, hwnd, 0,
	)
	postMessage.Call(hwnd, WM_NULL, 0, 0)

	switch cmd {
	case IDM_TOGGLE:
		setEnabled(!enabled)
	case IDM_EXIT:
		destroyWindow.Call(hwnd)
	}
}

// setEnabled はスクロール機能の有効/無効を切り替え、アイコンとツールチップを更新する。
// 無効時は押下状態をリセットし、以降の PgUp/PgDn はそのままアプリへ渡す。
func setEnabled(on bool) {
	mu.Lock()
	enabled = on
	if !on {
		up = false
		down = false
	}
	mu.Unlock()

	old := trayIcon
	trayIcon = makeIcon(on)

	nid := trayData()
	shellNotify.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
	destroyIcon.Call(old)
}

func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case WM_TRAYICON:
		switch uint32(lParam) & 0xFFFF {
		case WM_LBUTTONUP, WM_RBUTTONUP:
			showTrayMenu(hwnd)
		}
		return 0
	case WM_DESTROY:
		postQuitMessage.Call(0)
		return 0
	}
	// エクスプローラー再起動時にアイコンを復元
	if taskbarCreated != 0 && uint32(msg) == taskbarCreated {
		addTrayIcon()
		return 0
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}

// setupTray は非表示ウィンドウとトレイアイコンを作成する。
func setupTray(module uintptr) {
	name, _ := syscall.UTF16PtrFromString(className)
	tb, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	m, _, _ := registerWinMsg.Call(uintptr(unsafe.Pointer(tb)))
	taskbarCreated = uint32(m)

	trayIcon = makeIcon(enabled)

	wc := WNDCLASSEX{
		WndProc:   syscall.NewCallback(wndProc),
		Instance:  module,
		Icon:      trayIcon,
		ClassName: name,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	registerClass.Call(uintptr(unsafe.Pointer(&wc)))

	trayHwnd, _, _ = createWindow.Call(
		0,
		uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(name)),
		0,
		0, 0, 0, 0,
		0, 0, module, 0,
	)

	addTrayIcon()
}

func main() {
	runtime.LockOSThread()

	// 二重起動防止
	mname, _ := syscall.UTF16PtrFromString(mutexName)
	_, _, merr := createMutex.Call(0, 0, uintptr(unsafe.Pointer(mname)))
	if errno, ok := merr.(syscall.Errno); ok && errno == ERROR_ALREADY_EXISTS {
		return
	}

	callback := syscall.NewCallback(keyboardProc)

	module, _, _ := getModuleHandle.Call(0)

	h, _, err := setHook.Call(
		WH_KEYBOARD_LL,
		callback,
		module,
		0,
	)

	if h == 0 {
		panic(err)
	}

	hook = h
	defer unhook.Call(hook)

	setupTray(module)
	defer func() {
		removeTrayIcon()
		destroyIcon.Call(trayIcon)
	}()

	// ホイールを一定間隔で送信
	go func() {
		ticker := time.NewTicker(scrollInterval)
		defer ticker.Stop()

		for range ticker.C {
			mu.Lock()
			scrollUp := up && shiftHeld()
			scrollDown := down && shiftHeld()
			mu.Unlock()

			if scrollUp {
				scrollWheel(WHEEL_DELTA) // 上方向は正の値
			}

			if scrollDown {
				scrollWheel(-WHEEL_DELTA) // 下方向は負の値
			}
		}
	}()

	// Windowsメッセージループ
	var msg MSG

	for {
		r, _, _ := getMessage.Call(
			uintptr(unsafe.Pointer(&msg)),
			0, 0, 0,
		)

		if int32(r) <= 0 || msg.Message == WM_QUIT {
			break
		}

		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
