package main

import (
	"image"
	"math"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var mapKey = user32.NewProc("MapVirtualKeyW")
var sendInput = win.SendInput

type inputState struct {
	keys    [256]bool
	buttons [3]bool
}

func keyEvent(vk, scan uint16, flags uint32) {
	e := win.KEYBD_INPUT{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WVk: vk, WScan: scan, DwFlags: flags}}
	sendInput(1, unsafe.Pointer(&e), int32(unsafe.Sizeof(e)))
}

func (i *inputState) key(k int, down bool) {
	if k < 8 || k > 254 || (!down && !i.keys[k]) {
		return
	}
	scan, _, _ := mapKey.Call(uintptr(k), 4)
	var flags uint32
	if scan>>8 == 0xe0 {
		flags = win.KEYEVENTF_EXTENDEDKEY
	}
	if !down {
		flags |= win.KEYEVENTF_KEYUP
	}
	keyEvent(uint16(k), uint16(scan&255), flags)
	i.keys[k] = down
}

func mouse(flags uint32, x, y, data int32) {
	e := win.MOUSE_INPUT{Mi: win.MOUSEINPUT{Dx: x, Dy: y, MouseData: uint32(data), DwFlags: flags}}
	sendInput(1, unsafe.Pointer(&e), int32(unsafe.Sizeof(e)))
}

func (i *inputState) button(b int, down bool) {
	if b < 0 || b >= len(i.buttons) || down == i.buttons[b] {
		return
	}
	flag := [3]uint32{win.MOUSEEVENTF_LEFTDOWN, win.MOUSEEVENTF_MIDDLEDOWN, win.MOUSEEVENTF_RIGHTDOWN}[b]
	if !down {
		flag <<= 1
	}
	mouse(flag, 0, 0, 0)
	i.buttons[b] = down
}

func (i *inputState) release() {
	for k, held := range i.keys {
		if held {
			i.key(k, false)
		}
	}
	for b, held := range i.buttons {
		if held {
			i.button(b, false)
		}
	}
}

func offsetCursor(box image.Rectangle, pos image.Point, dx, dy float64) image.Point {
	if !pos.In(box) {
		pos = box.Min.Add(box.Size().Div(2))
	}
	pos.X = min(box.Max.X-1, max(box.Min.X, pos.X+int(math.Round(min(2000, max(-2000, dx))))))
	pos.Y = min(box.Max.Y-1, max(box.Min.Y, pos.Y+int(math.Round(min(2000, max(-2000, dy))))))
	return pos
}

func (i *inputState) apply(m message, box image.Rectangle) {
	switch m.Type {
	case "track":
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer physicalPixels()()
		var cursor win.POINT
		if win.GetCursorPos(&cursor) {
			p := offsetCursor(box, image.Pt(int(cursor.X), int(cursor.Y)), m.X, m.Y)
			win.SetCursorPos(int32(p.X), int32(p.Y))
		}
	case "relative":
		mouse(win.MOUSEEVENTF_MOVE, int32(min(2000, max(-2000, m.X))), int32(min(2000, max(-2000, m.Y))), 0)
	case "button":
		i.button(m.Button, m.Down)
	case "wheel":
		mouse(win.MOUSEEVENTF_WHEEL, 0, 0, int32(min(1200, max(-1200, m.Value))))
	case "key":
		i.key(m.Key, m.Down)
	case "text":
		if len(m.Text) > 4096 {
			return
		}
		for _, c := range utf16.Encode([]rune(m.Text)) {
			if c == '\n' {
				c = '\r'
			}
			keyEvent(0, c, win.KEYEVENTF_UNICODE)
			keyEvent(0, c, win.KEYEVENTF_UNICODE|win.KEYEVENTF_KEYUP)
		}
	case "release":
		i.release()
	}
}
