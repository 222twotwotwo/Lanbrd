package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"
	"github.com/lxn/win"
)

func TestLosslessDesktop(t *testing.T) {
	for _, size := range []image.Point{{2560, 1600}, {3840, 2160}, {1440, 3200}} {
		if presets[0].scale(image.Rectangle{Max: size}) != 1 || presets[0].quality != 0 {
			t.Fatal("default must preserve native pixels", size)
		}
	}
	// A non-aligned width exercises the last partial comparison block.
	src := image.NewRGBA(image.Rect(0, 0, 173, 79))
	dst := image.NewRGBA(src.Rect)
	var previous []byte
	var packet bytes.Buffer
	update := func(full bool) {
		t.Helper()
		packet.Reset()
		if err := encodeDesktop(&packet, src, 1, &previous); err != nil {
			t.Fatal(err)
		}
		data := packet.Bytes()
		if len(data) < 10 || data[0] != 3 || data[1] != 1 {
			t.Fatal("bad PNG header")
		}
		field := func(offset int) int { return int(binary.BigEndian.Uint16(data[offset:])) }
		if image.Pt(field(2), field(4)) != src.Rect.Size() {
			t.Fatal("canvas dimensions")
		}
		patch, err := png.Decode(bytes.NewReader(data[10:]))
		if err != nil {
			t.Fatal(err)
		}
		r := patch.Bounds().Add(image.Pt(field(6), field(8)))
		if !r.In(src.Rect) || full != (r == src.Rect) {
			t.Fatalf("unexpected region %v", r)
		}
		draw.Draw(dst, r, patch, image.Point{}, draw.Src)
		if !bytes.Equal(src.Pix, dst.Pix) {
			t.Fatal("desktop pixels changed in transit")
		}
	}
	draw.Draw(src, src.Rect, image.White, image.Point{}, draw.Src)
	update(true)
	packet.Reset()
	if err := encodeDesktop(&packet, src, 1, &previous); err != nil || packet.Len() != 0 {
		t.Fatal("unchanged frame was encoded", err)
	}
	for _, p := range []image.Point{{172, 78}, {64, 33}, {0, 0}} {
		src.SetRGBA(p.X, p.Y, color.RGBA{R: 255, B: 85, A: 255})
		update(false)
	}
	previous = nil
	update(true)
}

func TestTrackpad(t *testing.T) {
	box := image.Rect(-1920, -100, 0, 980)
	if p := offsetCursor(box, image.Pt(-700, 20), -10, 2); p != image.Pt(-710, 22) {
		t.Fatal(p)
	}
	if p := offsetCursor(box, image.Pt(-2, -90), 10, -30); p != image.Pt(-1, -100) {
		t.Fatal(p)
	}
	if p := offsetCursor(box, image.Pt(200, 300), 5, 5); p != image.Pt(-955, 445) {
		t.Fatal(p)
	}
}

func TestMotion(t *testing.T) {
	packet := []byte{1, 0xff, 0xf4, 0, 39, 0x81, 2, 3, 4}
	for i, mode := range []string{"track", "relative"} {
		packet[0] = byte(i + 1)
		var m message
		if !readMotion(bytes.NewReader(packet), &m) || m.Type != mode || m.X != -12 || m.Y != 39 || m.Seq != 0x81020304 {
			t.Fatal(m)
		}
	}
	for _, bad := range [][]byte{packet[:8], append(packet, 0), make([]byte, 9)} {
		if readMotion(bytes.NewReader(bad), &message{}) {
			t.Fatal("accepted invalid motion")
		}
	}
}

func TestVideoChannel(t *testing.T) {
	h, server, d := testServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{ctx: ctx, stop: cancel, split: true, ip: "127.0.0.1", token: "test-video"}
	h.mu.Lock()
	h.current = s
	h.mu.Unlock()
	connect := func(token string) {
		t.Helper()
		c, _, err := d.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/video", http.Header{"Origin": {server.URL}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(time.Second))
		if err := c.WriteJSON(message{Type: "video", Text: token}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.ReadMessage(); err == nil {
			t.Fatal("unexpected video data")
		}
		if ctx.Err() != nil {
			t.Fatal("rejected channel stopped control session")
		}
	}
	connect("unused")
	h.mu.Lock()
	attached := s.videoDone != nil
	s.videoDone = make(chan struct{})
	h.mu.Unlock()
	if attached {
		t.Fatal("invalid channel claimed the video slot")
	}
	connect(s.token)
}

func TestFiles(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{ctx: ctx, token: "session", ip: "192.0.2.1"}
	h := host{dir: t.TempDir()}
	request := func(method, name, token string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "https://example.org/files?name="+url.QueryEscape(name), strings.NewReader("sample"))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, name, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	request("GET", "", "session", 403)
	h.current = s
	request("GET", "", "other", 403)
	for _, name := range []string{"../file", "..\\file", "C:\\file", "a:b", "NUL", "dir/file", "file."} {
		request("POST", name, "session", 400)
	}
	request("POST", "测试.txt", "session", 201)
	request("POST", "测试.txt", "session", 409)
	if body := request("GET", "", "session", 200); !strings.Contains(body, "测试.txt") {
		t.Fatal(body)
	}
	if body := request("GET", "测试.txt", "session", 200); body != "sample" {
		t.Fatal(body)
	}
	cancel()
	request("GET", "测试.txt", "session", 403)
}

func testServer(t *testing.T) (*host, *httptest.Server, *websocket.Dialer) {
	t.Helper()
	h := &host{dir: t.TempDir(), linkKey: "test-link", refresh: func() {}}
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	d := &websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig, HandshakeTimeout: 3 * time.Second}
	return h, server, d
}
func dial(t *testing.T, server *httptest.Server, d *websocket.Dialer) *websocket.Conn {
	t.Helper()
	c, _, err := d.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/connect", http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	return c
}
func expect(t *testing.T, c *websocket.Conn, kind string) reply {
	t.Helper()
	var r reply
	if err := c.ReadJSON(&r); err != nil || r.Type != kind {
		t.Fatalf("want %s, got %q, err=%v", kind, r.Type, err)
	}
	return r
}

// Cursor messages are independent of the video, audio and control replies.
func readStream(t *testing.T, c *websocket.Conn, onCursor func(cursorState)) (int, []byte) {
	t.Helper()
	for {
		typ, b, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var m reply
		if typ != websocket.TextMessage || json.Unmarshal(b, &m) != nil || m.Type != "cursor" {
			return typ, b
		}
		if m.Cursor == nil || m.Cursor.Width <= 0 || m.Cursor.Height <= 0 || m.Cursor.Shape == "" {
			t.Fatal("invalid cursor", string(b))
		}
		if onCursor != nil {
			onCursor(*m.Cursor)
		}
	}
}

func TestAdmission(t *testing.T) {
	h, server, d := testServer(t)
	for _, path := range []string{"/", "/style.css", "/app.js"} {
		resp, err := server.Client().Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(path, err, resp.Status)
		}
	}
	_, resp, err := d.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/connect", http.Header{"Origin": {"https://example.org"}})
	if err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, hello := range []message{{Type: "ready"}, {Type: "ready", Text: "old-link"}, {Type: "key", Text: h.linkKey}} {
		c := dial(t, server, d)
		if err := c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		expect(t, c, "error")
		if h.status() != nil {
			t.Fatal("invalid link reserved control slot")
		}
	}
}

func TestCertificate(t *testing.T) {
	ip := net.ParseIP("192.168.1.2")
	cert, fingerprint, err := certificate([]endpoint{{network: &net.IPNet{IP: ip}}})
	if err != nil || len(fingerprint) != 64 || len(cert.Certificate) != 1 {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || leaf.VerifyHostname(ip.String()) != nil {
		t.Fatal("certificate lacks LAN IP", err)
	}
}

func TestInputRelease(t *testing.T) {
	original := sendInput
	defer func() { sendInput = original }()
	var keys []win.KEYBDINPUT
	var buttons []uint32
	sendInput = func(count uint32, ptr unsafe.Pointer, size int32) uint32 {
		if count != 1 || size != 40 {
			t.Fatalf("INPUT layout %d / %d", count, size)
		}
		if *(*uint32)(ptr) == win.INPUT_KEYBOARD {
			keys = append(keys, (*win.KEYBD_INPUT)(ptr).Ki)
		} else {
			buttons = append(buttons, (*win.MOUSE_INPUT)(ptr).Mi.DwFlags)
		}
		return 1
	}
	var controls inputState
	for _, m := range []message{
		{Type: "text", Text: "近"}, {Type: "key", Key: 87, Down: true},
		{Type: "button", Button: 2, Down: true}, {Type: "release"}, {Type: "release"},
	} {
		controls.apply(m, image.Rectangle{})
	}
	if len(keys) != 4 || keys[0].WScan != '近' || keys[0].DwFlags != win.KEYEVENTF_UNICODE ||
		keys[1].DwFlags != win.KEYEVENTF_UNICODE|win.KEYEVENTF_KEYUP ||
		keys[2].WVk != 87 || keys[3].WVk != 87 || keys[3].DwFlags != win.KEYEVENTF_KEYUP {
		t.Fatal(keys)
	}
	if len(buttons) != 2 || buttons[0] != win.MOUSEEVENTF_RIGHTDOWN || buttons[1] != win.MOUSEEVENTF_RIGHTUP {
		t.Fatal(buttons)
	}
}

// Run interactive checks only on a Windows desktop, never on build servers.
func TestSplitDesktop(t *testing.T) {
	if os.Getenv("LANBRD_TEST") != "1" {
		t.Skip("requires interactive Windows desktop")
	}
	h, server, d := testServer(t)
	defer h.shutdown()
	control := dial(t, server, d)
	control.WriteJSON(message{Type: "ready", Text: h.linkKey, Split: true, H264: true, Opus: true})
	hello := expect(t, control, "connected")
	control.WriteJSON(message{Type: "quality", Value: 1})
	video, _, err := d.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/video", http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer video.Close()
	video.SetReadDeadline(time.Now().Add(8 * time.Second))
	video.WriteJSON(message{Type: "video", Text: hello.Token})
	// Do not read or acknowledge video until control has replied.
	control.WriteJSON(message{Type: "ping", Text: "hello"})
	typ, data := readStream(t, control, nil)
	var pong reply
	if typ != websocket.TextMessage || json.Unmarshal(data, &pong) != nil || pong.Type != "pong" || pong.Text != "hello" {
		t.Fatal("control channel stalled or received video")
	}
	typ, data = readStream(t, video, nil)
	if typ != websocket.BinaryMessage || len(data) < 6 || (data[0] != 1 && data[0] != 4) {
		t.Fatal("missing video")
	}
	if data[0] == 4 && !bytes.Contains(data[2:], []byte{0, 0, 1}) {
		t.Fatal("missing Annex B start code")
	}
	t.Logf("first video type %d, bytes %d", data[0], len(data))
	control.WriteJSON(message{Type: "jpeg"})
	for i := 0; i < 3; i++ {
		control.WriteJSON(message{Type: "ack"})
		_, data = readStream(t, video, nil)
		if data[0] == 1 {
			if _, err = jpeg.DecodeConfig(bytes.NewReader(data[2:])); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("JPEG fallback failed")
}

func TestLocalDesktop(t *testing.T) {
	if os.Getenv("LANBRD_TEST") != "1" {
		t.Skip("requires interactive Windows desktop")
	}
	h, server, d := testServer(t)
	c := dial(t, server, d)
	c.WriteJSON(message{Type: "ready", Text: h.linkKey})
	expect(t, c, "connected")
	s := h.status()
	other := dial(t, server, d)
	other.WriteJSON(message{Type: "ready", Text: h.linkKey})
	expect(t, other, "busy")
	var cursor cursorState
	onCursor := func(p cursorState) { cursor = p }
	ty, first := readStream(t, c, onCursor)
	if ty != websocket.BinaryMessage || len(first) < 10 || first[0] != 3 {
		t.Fatal("missing initial lossless frame")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(first[10:]))
	if err != nil || cfg.Width != s.screens[0].Dx() || cfg.Height != s.screens[0].Dy() {
		t.Fatal("unexpected desktop resolution", cfg, err)
	}
	t.Logf("native desktop %d x %d", cfg.Width, cfg.Height)
	c.WriteJSON(message{Type: "ack"})
	c.WriteJSON(message{Type: "screen", Value: 0, Seq: 42})
	c.WriteJSON(message{Type: "quality", Value: 1})
	c.WriteJSON(message{Type: "audio", Down: true})
	start := time.Now()
	frames, sound := 0, 0
	for time.Since(start) < 2*time.Second {
		ty, b := readStream(t, c, onCursor)
		if ty != websocket.BinaryMessage {
			t.Fatal(string(b))
		}
		if b[0] == 2 {
			sound++
			continue
		}
		if b[0] == 3 {
			c.WriteJSON(message{Type: "ack"})
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(b[2:]))
		if err != nil || max(cfg.Width, cfg.Height) > presets[1].longEdge {
			t.Fatal("unexpected game frame", cfg, err)
		}
		frames++
		c.WriteJSON(message{Type: "ack"})
	}
	t.Logf("%d frames and %d audio packets in %s", frames, sound, time.Since(start))
	if cursor.Seq != 42 || cursor.Screen != 0 || cursor.Width != cfg.Width || cursor.Height != cfg.Height {
		t.Fatal("missing cursor acknowledgement in native coordinates", cursor)
	}
	h.disconnect()
	<-s.done
	if frames == 0 {
		t.Fatal("no video")
	}
}
