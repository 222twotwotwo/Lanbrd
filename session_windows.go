package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"image"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/gorilla/websocket"
)

type host struct {
	mu               sync.Mutex
	current          *session
	saver            *privacyMode
	dir              string
	linkKey          string
	refresh          func()
	privacyAvailable bool
	closing          bool
}

type session struct {
	ctx             context.Context
	stop            context.CancelFunc
	done            chan struct{}
	ip, token       string
	conn            *websocket.Conn
	write           sync.Mutex
	screens         []image.Rectangle
	screen, quality atomic.Int32
	cursorSeq       atomic.Uint64
	refreshFrame    atomic.Bool
	flight          atomic.Int32
	split           bool
	videoDone       chan struct{} // guarded by host.mu
	h264, opus      atomic.Bool
}

func (h *host) status() *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.current
}
func (h *host) disconnect() {
	if s := h.status(); s != nil {
		s.stop()
	}
	h.stopPrivacy()
}

// Release the host-owned saver even if the last viewer already left.
func (h *host) shutdown() {
	h.mu.Lock()
	h.closing = true
	s := h.current
	h.mu.Unlock()
	if s != nil {
		s.stop()
		<-s.done
	}
	h.stopPrivacy()
}

func (h *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' wss://"+r.Host+"; img-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	switch r.URL.Path {
	case "/favicon.ico":
		w.WriteHeader(http.StatusNoContent)
	case "/", "/app.js", "/style.css", "/gopus-license.txt":
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		http.ServeFileFS(w, r, assets, "web"+path)
	case "/connect", "/video":
		if r.Header.Get("Origin") != "https://"+r.Host {
			http.Error(w, "来源不符", 403)
			return
		}
		if r.URL.Path == "/video" {
			h.connectVideo(w, r, ip)
		} else {
			h.connect(w, r, ip)
		}
	case "/files":
		s := h.status()
		if s == nil || s.ctx.Err() != nil || ip != s.ip || r.Header.Get("Authorization") != "Bearer "+s.token {
			http.Error(w, "未授权", 403)
			return
		}
		h.files(w, r, s)
	default:
		http.NotFound(w, r)
	}
}

// Keep large video writes off the latency-sensitive control and audio socket.
func (h *host) connectVideo(w http.ResponseWriter, r *http.Request, ip string) {
	s := h.status()
	if s == nil || !s.split || s.ip != ip || s.ctx.Err() != nil {
		http.Error(w, "未授权", 403)
		return
	}
	conn, err := (&websocket.Upgrader{HandshakeTimeout: 5 * time.Second}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1024)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var m message
	if conn.ReadJSON(&m) != nil || m.Type != "video" || subtle.ConstantTimeCompare([]byte(m.Text), []byte(s.token)) != 1 {
		return
	}
	h.mu.Lock()
	if s.videoDone != nil || s.ctx.Err() != nil {
		h.mu.Unlock()
		return
	}
	s.videoDone = make(chan struct{})
	h.mu.Unlock()
	defer close(s.videoDone)
	defer s.stop()
	closeOnStop := context.AfterFunc(s.ctx, func() { conn.Close() })
	defer closeOnStop()
	conn.SetReadDeadline(time.Time{})
	// A quiet desktop might never write another frame. Detect a closed
	// video socket even then, so input stops when the viewer loses video.
	go func() {
		conn.NextReader()
		s.stop()
	}()
	s.video(conn)
}

func (h *host) connect(w http.ResponseWriter, r *http.Request, ip string) {
	conn, err := (&websocket.Upgrader{HandshakeTimeout: 5 * time.Second}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(r.Context())
	s := &session{ctx: ctx, stop: cancel, conn: conn, ip: ip, token: rand.Text(), done: make(chan struct{})}
	defer cancel()
	// Verify the URL fragment over WSS before reserving the control slot.
	conn.SetReadLimit(1024)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hello message
	if conn.ReadJSON(&hello) != nil {
		return
	}
	if hello.Type != "ready" || h.linkKey == "" || subtle.ConstantTimeCompare([]byte(hello.Text), []byte(h.linkKey)) != 1 {
		s.json(reply{Type: "error", Text: "控制链接无效或已过期，请使用主机当前的完整链接。"})
		return
	}
	conn.SetReadLimit(128 << 10)
	s.split = hello.Split
	if !s.split {
		s.videoDone = make(chan struct{})
	}
	s.h264.Store(hello.H264)
	s.opus.Store(hello.Opus)
	s.screens = monitorBounds()
	if len(s.screens) == 0 {
		s.json(reply{Type: "error", Text: "主机没有可用屏幕"})
		return
	}
	h.mu.Lock()
	if h.current != nil || h.closing {
		h.mu.Unlock()
		s.json(reply{Type: "busy"})
		return
	}
	h.current = s
	h.mu.Unlock()
	closeOnStop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		cancel()
		// DXGI allows only one duplication per output in this process.
		// Keep the slot reserved until the old video thread releases it.
		h.mu.Lock()
		videoDone := s.videoDone
		h.mu.Unlock()
		if videoDone != nil {
			<-videoDone
		}
		closeOnStop()
		h.mu.Lock()
		h.current = nil
		h.mu.Unlock()
		close(s.done)
		h.refresh()
	}()
	h.refresh()
	name, _ := os.Hostname()
	s.json(reply{Type: "connected", Text: name, Token: s.token, Screens: len(s.screens), Private: h.private()})
	s.run(h)
}

type reply struct {
	Type    string       `json:"type"`
	Text    string       `json:"text,omitempty"`
	Token   string       `json:"token,omitempty"`
	Screens int          `json:"screens,omitempty"`
	Private bool         `json:"private,omitempty"`
	Cursor  *cursorState `json:"cursor,omitempty"`
}

type message struct {
	Type, Text         string
	X, Y               float64
	Key, Button, Value int
	Down, Private      bool
	Seq                uint64
	Split, H264, Opus  bool
}

func (s *session) send(kind int, b []byte) {
	s.write.Lock()
	defer s.write.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if s.conn.WriteMessage(kind, b) != nil {
		s.stop()
	}
}

func (s *session) json(r reply) {
	b, _ := json.Marshal(r)
	s.send(websocket.TextMessage, b)
}

// Pointer motion is the high-frequency path. Unlike button/key events it
// has a fixed payload: mode, signed dx/dy and a big-endian acknowledgement ID.
func readMotion(r io.Reader, m *message) bool {
	var b [10]byte
	n, err := io.ReadFull(r, b[:])
	if n != 9 || err != io.ErrUnexpectedEOF || (b[0] != 1 && b[0] != 2) {
		return false
	}
	m.Type = "track"
	if b[0] == 2 {
		m.Type = "relative"
	}
	m.X = float64(int16(binary.BigEndian.Uint16(b[1:])))
	m.Y = float64(int16(binary.BigEndian.Uint16(b[3:])))
	m.Seq = uint64(binary.BigEndian.Uint32(b[5:]))
	return true
}

func (s *session) run(h *host) {
	defer s.stop()
	var controls inputState
	defer controls.release()
	if !s.split {
		go func() { defer close(s.videoDone); s.video(nil) }()
	}
	go s.cursors()
	stopAudio := func() {}
	defer func() { stopAudio() }()
	for s.ctx.Err() == nil {
		s.conn.SetReadDeadline(time.Now().Add(12 * time.Second))
		var m message
		kind, r, err := s.conn.NextReader()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if !readMotion(r, &m) {
				return
			}
		} else if json.NewDecoder(r).Decode(&m) != nil {
			return
		}
		if s.ctx.Err() != nil {
			return
		}
		switch m.Type {
		case "ping":
			s.json(reply{Type: "pong", Text: m.Text})
		case "ack":
			if s.flight.Load() > 0 {
				s.flight.Add(-1)
			}
		case "quality":
			if m.Value >= 0 && m.Value < len(presets) {
				s.quality.Store(int32(m.Value))
				s.refreshFrame.Store(true)
			}
		case "refresh":
			s.refreshFrame.Store(true)
		case "jpeg":
			s.h264.Store(false)
			s.refreshFrame.Store(true)
		case "pcm":
			s.opus.Store(false)
		case "screen":
			if m.Value >= 0 && m.Value < len(s.screens) {
				controls.release()
				s.screen.Store(int32(m.Value))
				s.cursorSeq.Store(m.Seq)
				s.refreshFrame.Store(true)
			}
		case "audio", "privacy":
			stopAudio()
			stopAudio = func() {}
			// Audio playback alone can never clear a retained screen saver.
			if m.Type == "privacy" || m.Private {
				if m.Private {
					if err := h.startPrivacy(s); err != nil {
						s.json(reply{Type: "audioError", Private: h.private(), Text: "屏保未开启 · " + err.Error()})
						continue
					}
				} else {
					h.stopPrivacy()
				}
				s.refreshFrame.Store(true)
				s.json(reply{Type: "privacy", Private: h.private()})
				h.refresh()
			}
			if m.Down {
				ctx, cancel := context.WithCancel(s.ctx)
				done := make(chan struct{})
				stopAudio = func() { cancel(); <-done }
				go func(private bool) {
					defer close(done)
					defer cancel()
					if err := s.audio(ctx, private); err != nil && ctx.Err() == nil {
						s.json(reply{Type: "audioError", Private: h.private(), Text: "声音未开启 · " + err.Error()})
					}
				}(h.private())
			}
		case "readClip":
			text := mygo.Clipboard.ReadText()
			if len(text) > 65536 {
				s.json(reply{Type: "error", Text: "剪贴板文本超过 64 KB"})
			} else {
				s.json(reply{Type: "clip", Text: text})
			}
		case "writeClip":
			if len(m.Text) > 65536 || mygo.Clipboard.Write(transfer.TextData(m.Text)) != nil {
				s.json(reply{Type: "error", Text: "写入失败，请使用 64 KB 以内的文本"})
			} else {
				s.json(reply{Type: "notice", Text: "已写入主机剪贴板"})
			}
		default:
			controls.apply(m, s.screens[s.screen.Load()])
			if m.Type == "track" || m.Type == "relative" {
				s.cursorSeq.Store(m.Seq)
			}
		}
	}
}
