package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/gorilla/websocket"
	"github.com/lxn/win"
	"github.com/moutend/go-wca/pkg/wca"
)

func TestEnterGesture(t *testing.T) {
	var g enterGesture
	if g.press(true, 100) || g.press(true, 140) || g.press(false, 155) {
		t.Fatal("single press or held key triggered exit")
	}
	if g.press(true, 750) || g.press(false, 780) {
		t.Fatal("slow presses triggered exit")
	}
	if !g.press(true, 910) {
		t.Fatal("double Enter not detected")
	}
}

func TestSaverImage(t *testing.T) {
	src, err := png.Decode(bytes.NewReader(saverPNG))
	if err != nil {
		t.Fatal(err)
	}
	dib, err := saverImage()
	if err != nil || dib.Rect != src.Bounds() {
		t.Fatal("invalid picture", err)
	}
	for y := 0; y < dib.Rect.Dy(); y += 13 {
		for x := 0; x < dib.Rect.Dx(); x += 19 {
			r, g, b, _ := src.At(x, y).RGBA()
			p := dib.RGBAAt(x, y)
			if p.B != byte(r>>8) || p.G != byte(g>>8) || p.R != byte(b>>8) {
				t.Fatal("picture color mismatch")
			}
		}
	}
	if r := saverCrop(image.Pt(1216, 832), image.Pt(2560, 1600)); r != image.Rect(0, 36, 1216, 796) {
		t.Fatal(r)
	}
	if r := saverCrop(image.Pt(1216, 832), image.Pt(900, 1600)); r != image.Rect(374, 0, 842, 832) {
		t.Fatal(r)
	}
}

func waitPrivacy(t *testing.T, c *websocket.Conn, enabled bool) {
	t.Helper()
	for {
		typ, b := readStream(t, c, nil)
		if typ == websocket.TextMessage {
			var m reply
			if json.Unmarshal(b, &m) != nil || m.Type != "privacy" || m.Private != enabled {
				t.Fatal(string(b))
			}
			return
		}
		if b[0] != 2 && b[0] != 5 {
			c.WriteJSON(message{Type: "ack"})
		}
	}
}

// This check briefly covers all monitors and mutes local playback.
func TestPrivacyRestore(t *testing.T) {
	if os.Getenv("LANBRD_PRIVACY_TEST") != "1" {
		t.Skip("requires interactive Windows 11 desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		t.Fatal(err)
	}
	defer ole.CoUninitialize()
	device, err := defaultOutput()
	if err != nil {
		t.Fatal(err)
	}
	defer device.Release()
	var volume *wca.IAudioEndpointVolume
	if err = device.Activate(wca.IID_IAudioEndpointVolume, wca.CLSCTX_ALL, nil, &volume); err != nil {
		t.Fatal(err)
	}
	defer volume.Release()
	old, err := isMuted(volume)
	if err != nil {
		t.Fatal(err)
	}
	defer volume.SetMute(old, nil)
	for i, alreadyMuted := range []bool{old, true, true} {
		if i == 1 && !old {
			if err = volume.SetMute(true, nil); err != nil {
				t.Fatal(err)
			}
		}
		h, server, d := testServer(t)
		h.privacyAvailable = true
		defer h.shutdown()
		c := dial(t, server, d)
		c.WriteJSON(message{Type: "ready", Text: h.linkKey})
		expect(t, c, "connected")
		s := h.status()
		c.WriteJSON(message{Type: "privacy", Down: true, Private: true})
		waitPrivacy(t, c, true)
		w, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(curtainClass)), 0)
		if !win.IsWindowVisible(win.HWND(w)) {
			t.Fatal("missing privacy screen")
		}
		if muted, err := isMuted(volume); err != nil || !muted {
			t.Fatal("speaker not muted", err)
		}
		c.UnderlyingConn().Close()
		select {
		case <-s.done:
		case <-time.After(8 * time.Second):
			t.Fatal("session did not end")
		}
		if !win.IsWindowVisible(win.HWND(w)) || !h.private() {
			t.Fatal("disconnect removed saver")
		}
		if muted, err := isMuted(volume); err != nil || !muted {
			t.Fatal("disconnect removed mute", err)
		}
		if i == 0 {
			c = dial(t, server, d)
			c.WriteJSON(message{Type: "ready", Text: h.linkKey})
			if !expect(t, c, "connected").Private {
				t.Fatal("missing reconnect state")
			}
			c.WriteJSON(message{Type: "audio", Down: true})
			c.WriteJSON(message{Type: "audio", Down: false})
			c.WriteJSON(message{Type: "ping", Text: "check"})
			for {
				typ, b := readStream(t, c, nil)
				if typ == websocket.TextMessage {
					var m reply
					if json.Unmarshal(b, &m) != nil || m.Type != "pong" {
						t.Fatal(string(b))
					}
					break
				}
				if b[0] != 2 {
					c.WriteJSON(message{Type: "ack"})
				}
			}
			if !win.IsWindowVisible(win.HWND(w)) || !h.private() {
				t.Fatal("sound toggle removed saver")
			}
			c.WriteJSON(message{Type: "privacy", Private: false})
			waitPrivacy(t, c, false)
		} else if i == 1 {
			h.disconnect()
		} else {
			h.shutdown()
		}
		if win.IsWindowVisible(win.HWND(w)) {
			t.Fatal("privacy screen remained visible")
		}
		if restored, err := isMuted(volume); err != nil || restored != alreadyMuted {
			t.Fatal("original mute state not restored", err)
		}
		h.shutdown()
		t.Logf("kept saver over disconnect, restored original mute state %t", alreadyMuted)
	}
}
