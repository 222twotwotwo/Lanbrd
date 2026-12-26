package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"sync"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	curtainClass, _ = windows.UTF16PtrFromString("LanbrdPrivacy")
	curtainTitle, _ = windows.UTF16PtrFromString("Lanbrd · 隐私屏保")
	setLayered      = user32.NewProc("SetLayeredWindowAttributes")
	setAffinity     = user32.NewProc("SetWindowDisplayAffinity")
	registerCurtain = sync.OnceValue(func() bool {
		c := win.WNDCLASSEX{LpfnWndProc: windows.NewCallback(curtainProc), HInstance: win.GetModuleHandle(nil), HbrBackground: win.HBRUSH(win.GetStockObject(win.BLACK_BRUSH)), LpszClassName: curtainClass}
		c.CbSize = uint32(unsafe.Sizeof(c))
		return win.RegisterClassEx(&c) != 0
	})
)

//go:embed screensaver.png
var saverPNG []byte

var saverImage = sync.OnceValues(func() (*image.RGBA, error) {
	src, err := png.Decode(bytes.NewReader(saverPNG))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	dib := image.NewRGBA(b)
	draw.Draw(dib, b, src, b.Min, draw.Src)
	// Windows 32-bit DIBs use BGRA.
	for p := dib.Pix; len(p) > 0; p = p[4:] {
		p[0], p[2] = p[2], p[0]
	}
	return dib, nil
})

var stretchDIBits = windows.NewLazySystemDLL("gdi32.dll").NewProc("StretchDIBits")

// Center-crop without stretching the picture or leaving bars on any monitor.
func saverCrop(src, dst image.Point) image.Rectangle {
	w, h := src.X, src.Y
	if w*dst.Y > h*dst.X {
		w = max(1, h*dst.X/dst.Y)
	} else {
		h = max(1, w*dst.Y/dst.X)
	}
	p := image.Pt((src.X-w)/2, (src.Y-h)/2)
	return image.Rectangle{Min: p, Max: p.Add(image.Pt(w, h))}
}

func drawSaver(dc win.HDC, width, height int32) {
	if width < 1 || height < 1 {
		return
	}
	img, _ := saverImage()
	crop := saverCrop(img.Rect.Size(), image.Pt(int(width), int(height)))
	header := win.BITMAPINFOHEADER{BiWidth: int32(img.Rect.Dx()), BiHeight: -int32(img.Rect.Dy()), BiPlanes: 1, BiBitCount: 32}
	header.BiSize = uint32(unsafe.Sizeof(header))
	win.SetStretchBltMode(dc, win.HALFTONE)
	win.SetBrushOrgEx(dc, 0, 0, nil)
	stretchDIBits.Call(uintptr(dc), 0, 0, uintptr(width), uintptr(height), uintptr(crop.Min.X), uintptr(crop.Min.Y),
		uintptr(crop.Dx()), uintptr(crop.Dy()), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&header)), win.DIB_RGB_COLORS, win.SRCCOPY)
}

func curtainProc(w win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_DISPLAYCHANGE, win.WM_CLOSE:
		win.PostQuitMessage(0)
		return 0
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		dc := win.BeginPaint(w, &ps)
		defer win.EndPaint(w, &ps)
		var r win.RECT
		win.GetClientRect(w, &r)
		drawSaver(dc, r.Right, r.Bottom)
		return 0
	}
	return win.DefWindowProc(w, msg, wp, lp)
}

// A click-through, non-activating local window. On supported DWM desktops,
// WDA_EXCLUDEFROMCAPTURE keeps the curtain out of the remote video.
func showCurtain(box image.Rectangle) (win.HWND, error) {
	if _, err := saverImage(); err != nil {
		return 0, err
	}
	if !registerCurtain() {
		return 0, fmt.Errorf("无法注册隐私屏保窗口")
	}
	const styles = win.WS_EX_TOPMOST | win.WS_EX_NOACTIVATE | win.WS_EX_TOOLWINDOW | win.WS_EX_LAYERED | win.WS_EX_TRANSPARENT
	w := win.CreateWindowEx(styles, curtainClass, curtainTitle, win.WS_POPUP, int32(box.Min.X), int32(box.Min.Y), int32(box.Dx()), int32(box.Dy()), 0, 0, win.GetModuleHandle(nil), nil)
	if w == 0 {
		return 0, fmt.Errorf("无法创建隐私屏保")
	}
	ok, _, err := setLayered.Call(uintptr(w), 0, 255, 2)
	if ok != 0 {
		ok, _, err = setAffinity.Call(uintptr(w), 0x11)
	}
	if ok == 0 {
		win.DestroyWindow(w)
		return 0, fmt.Errorf("系统不支持隐私屏保: %w", err)
	}
	if !win.SetWindowPos(w, win.HWND_TOPMOST, int32(box.Min.X), int32(box.Min.Y), int32(box.Dx()), int32(box.Dy()), win.SWP_NOACTIVATE|win.SWP_SHOWWINDOW) {
		win.DestroyWindow(w)
		return 0, fmt.Errorf("无法显示隐私屏保")
	}
	win.UpdateWindow(w)
	if !win.IsWindowVisible(w) {
		win.DestroyWindow(w)
		return 0, fmt.Errorf("隐私屏保未能显示")
	}
	return w, nil
}
