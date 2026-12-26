package main

import (
	"context"
	"fmt"
	"image"
	"log"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// The host owns the local windows and mute snapshot across viewer sessions.
// No media, input or connection is retained after the viewer disconnects.
type privacyMode struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *host) private() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.saver != nil
}

func (h *host) stopPrivacy() {
	h.mu.Lock()
	p := h.saver
	h.mu.Unlock()
	if p != nil {
		p.cancel()
		<-p.done
	}
}

func (h *host) startPrivacy(s *session) error {
	h.mu.Lock()
	if !h.privacyAvailable {
		h.mu.Unlock()
		return fmt.Errorf("主机紧急断开快捷键不可用，请先关闭占用 Ctrl + Alt + F12 的应用并重启 Lanbrd")
	}
	if h.closing || s.ctx.Err() != nil || h.current != s {
		h.mu.Unlock()
		return context.Canceled
	}
	if h.saver != nil {
		h.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &privacyMode{cancel: cancel, done: make(chan struct{})}
	h.saver = p
	h.mu.Unlock()

	ready := make(chan error, 1)
	go func(screens []image.Rectangle) {
		defer cancel()
		err := runSaver(ctx, screens, ready)
		h.mu.Lock()
		if ctx.Err() == nil && err == nil && h.current != nil {
			// Local exit also ends the remote control session.
			h.current.stop()
		}
		h.saver = nil
		h.mu.Unlock()
		close(p.done)
		if err != nil {
			ready <- err
		}
		h.refresh()
	}(s.screens)
	return <-ready
}

// A held Enter produces repeated key-down notifications, not a double tap.
type enterGesture struct {
	held, armed bool
	last        uint32
}

func (g *enterGesture) press(down bool, ms uint32) bool {
	if !down {
		g.held = false
		return false
	}
	if g.held {
		return false
	}
	g.held = true
	double := g.armed && ms-g.last <= 600
	g.armed = !double
	g.last = ms
	return double
}

// The callback runs on the single screen saver thread. Only physical Enter
// is consumed. SendInput events from the remote desktop pass through.
var (
	localEnter enterGesture
	nextKey    = user32.NewProc("CallNextHookEx")
	enterProc  = windows.NewCallback(func(code int32, wp uintptr, event *struct{ Key, Scan, Flags, Time uint32 }) uintptr {
		const injected = 0x10
		if code == 0 && event.Key == win.VK_RETURN && event.Flags&injected == 0 {
			if localEnter.press(event.Flags&0x80 == 0, event.Time) {
				win.PostQuitMessage(0)
			}
			return 1
		}
		r, _, _ := nextKey.Call(0, uintptr(code), wp, uintptr(unsafe.Pointer(event)))
		return r
	})
)

func runSaver(ctx context.Context, screens []image.Rectangle, ready chan<- error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil && err.(*ole.OleError).Code() != 1 {
		return err
	}
	defer ole.CoUninitialize()
	defer physicalPixels()()
	if !slices.Equal(monitorBounds(), screens) {
		return fmt.Errorf("显示器已变化，请重新连接")
	}
	outputs := make(mutedOutputs)
	defer outputs.restore()
	if err := outputs.mute(); err != nil {
		return fmt.Errorf("无法静音播放设备：%w", err)
	}
	for _, box := range screens {
		w, err := showCurtain(box)
		if err != nil {
			return err
		}
		defer win.DestroyWindow(w)
	}
	localEnter = enterGesture{}
	const keyboardLL = 13
	hook, _, err := user32.NewProc("SetWindowsHookExW").Call(keyboardLL, enterProc, uintptr(win.GetModuleHandle(nil)), 0)
	if hook == 0 {
		return fmt.Errorf("无法启用双按回车：%w", err)
	}
	defer user32.NewProc("UnhookWindowsHookEx").Call(hook)
	ready <- nil
	tick := time.NewTicker(8 * time.Millisecond)
	defer tick.Stop()
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-check.C:
			if err := outputs.mute(); err != nil {
				log.Print("检查播放设备失败，稍后重试：", err)
			}
		case <-tick.C:
			var msg win.MSG
			for win.PeekMessage(&msg, 0, 0, 0, win.PM_REMOVE) {
				if msg.Message == win.WM_DISPLAYCHANGE || msg.Message == win.WM_CLOSE || msg.Message == win.WM_QUIT {
					return nil
				}
				win.DispatchMessage(&msg)
			}
		}
	}
}
