package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"runtime"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var enumMonitors = user32.NewProc("EnumDisplayMonitors")
var setThreadDPI = user32.NewProc("SetThreadDpiAwarenessContext")
var collectMonitor = windows.NewCallback(func(_ uintptr, _ uintptr, r *win.RECT, boxes *[]image.Rectangle) uintptr {
	box := image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom))
	if !box.Empty() {
		*boxes = append(*boxes, box)
	}
	return 1
})

// Call on a locked OS thread so window and capture coordinates use
// physical pixels even when monitors have different scaling factors.
func physicalPixels() func() {
	if setThreadDPI.Find() == nil {
		old, _, _ := setThreadDPI.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
		if old != 0 {
			return func() { setThreadDPI.Call(old) }
		}
	}
	return func() {}
}

func monitorBounds() []image.Rectangle {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer physicalPixels()()
	var boxes []image.Rectangle
	if ok, _, _ := enumMonitors.Call(0, 0, collectMonitor, uintptr(unsafe.Pointer(&boxes))); ok == 0 {
		return nil
	}
	return boxes
}

type preset struct{ longEdge, fps, quality int }

var presets = []preset{
	{0, 30, 0}, // Original resolution, lossless PNG updates
	{1280, 60, 85},
	{2560, 25, 95},
	{1600, 30, 92},
}

func (p preset) scale(box image.Rectangle) float64 {
	if p.longEdge == 0 {
		return 1
	}
	return min(1, float64(p.longEdge)/float64(max(box.Dx(), box.Dy())))
}

func (s *session) video(conn *websocket.Conn) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer physicalPixels()()
	timer := time.NewTimer(0)
	defer timer.Stop()
	var buf bytes.Buffer
	var previous []byte
	var stream *desktopStream
	closeStream := func() {
		if stream != nil {
			stream.close()
			stream = nil
		}
	}
	defer closeStream()
	var last preset
	var monitor int32 = -1
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}
		// Capture the newest desktop only after the browser frees a slot.
		if s.flight.Load() >= 2 {
			timer.Reset(2 * time.Millisecond)
			continue
		}
		refresh := s.refreshFrame.Swap(false)
		p := presets[s.quality.Load()]
		index := s.screen.Load()
		box := s.screens[index]
		if p != last || monitor != index || (refresh && stream != nil && stream.h264) {
			closeStream()
			refresh = true
			last, monitor = p, index
			if p.quality == 0 || s.h264.Load() {
				var err error
				stream, err = openStream(box, p)
				if err != nil {
					log.Print("使用兼容采集模式 · ", err)
				}
			}
		}
		if refresh {
			previous = nil
		}
		fps := p.fps
		if stream != nil && stream.h264 {
			fps = 60
		}
		timer.Reset(time.Second / time.Duration(fps))
		buf.Reset()
		var packet []byte
		var err error
		if stream != nil {
			packet, err = stream.read(refresh)
			if err != nil {
				log.Print("切换到兼容采集模式 · ", err)
				closeStream()
				previous = nil
			} else if len(packet) == 0 {
				continue
			} else if stream.h264 {
				packet[0], packet[1] = 4, byte(index)
			} else {
				img := &image.RGBA{Pix: packet[2:], Stride: box.Dx() * 4, Rect: image.Rectangle{Max: box.Size()}}
				err = encodeDesktop(&buf, img, byte(index), &previous)
				packet = buf.Bytes()
			}
		}
		if stream == nil {
			err = capture(&buf, box, p, byte(index), &previous)
			packet = buf.Bytes()
		}
		if err != nil {
			s.json(reply{Type: "error", Text: "屏幕采集失败，请检查桌面是否已锁定"})
			timer.Reset(time.Second)
			continue
		}
		if len(packet) == 0 {
			continue
		}
		s.flight.Add(1)
		if conn == nil {
			s.send(websocket.BinaryMessage, packet)
		} else {
			conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if conn.WriteMessage(websocket.BinaryMessage, packet) != nil {
				return
			}
		}
	}
}

type cursorState struct {
	Seq    uint64 `json:"seq"`
	Screen int32  `json:"screen"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Shape  string `json:"shape"`
}

var cursorInfo = user32.NewProc("GetCursorInfo")
var cursorShapes = func() map[uintptr]string {
	load := user32.NewProc("LoadCursorW")
	shapes := make(map[uintptr]string)
	for id, name := range map[uintptr]string{
		win.IDC_IBEAM: "text", win.IDC_HAND: "hand", win.IDC_CROSS: "cross",
		win.IDC_SIZEWE: "ew", win.IDC_SIZENS: "ns", win.IDC_SIZENWSE: "nwse", win.IDC_SIZENESW: "nesw",
	} {
		if handle, _, _ := load.Call(0, id); handle != 0 {
			shapes[handle] = name
		}
	}
	return shapes
}()

// Sample after reading the sequence, so a concurrent move is never
// acknowledged using a position from before it was applied.
func (s *session) readCursor() cursorState {
	seq := s.cursorSeq.Load()
	index := s.screen.Load()
	box := s.screens[index]
	c := cursorState{Seq: seq, Screen: index, Width: box.Dx(), Height: box.Dy(), X: -1, Y: -1, Shape: "hidden"}
	var ci struct {
		Size, Flags uint32
		Cursor      uintptr
		Point       win.POINT
	}
	ci.Size = uint32(unsafe.Sizeof(ci))
	if ok, _, _ := cursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok != 0 {
		c.X, c.Y = int(ci.Point.X)-box.Min.X, int(ci.Point.Y)-box.Min.Y
		if ci.Flags == 1 {
			c.Shape = cursorShapes[ci.Cursor]
			if c.Shape == "" {
				c.Shape = "arrow"
			}
		}
	}
	return c
}

func (s *session) cursors() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer physicalPixels()()
	tick := time.NewTicker(16 * time.Millisecond)
	defer tick.Stop()
	var last cursorState
	for {
		if c := s.readCursor(); c != last {
			s.json(reply{Type: "cursor", Cursor: &c})
			last = c
		}
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func capture(buf *bytes.Buffer, box image.Rectangle, p preset, index byte, previous *[]byte) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer physicalPixels()()
	err := errors.New("GDI screen capture failed")
	scale := p.scale(box)
	w, h := max(1, int(float64(box.Dx())*scale)), max(1, int(float64(box.Dy())*scale))
	src := win.GetDC(0)
	if src == 0 {
		return err
	}
	defer win.ReleaseDC(0, src)
	dst := win.CreateCompatibleDC(src)
	if dst == 0 {
		return err
	}
	defer win.DeleteDC(dst)
	header := win.BITMAPINFOHEADER{BiWidth: int32(w), BiHeight: -int32(h), BiPlanes: 1, BiBitCount: 32}
	header.BiSize = uint32(unsafe.Sizeof(header))
	var ptr unsafe.Pointer
	bitmap := win.CreateDIBSection(src, &header, win.DIB_RGB_COLORS, &ptr, 0, 0)
	if bitmap == 0 {
		return err
	}
	defer win.DeleteObject(win.HGDIOBJ(bitmap))
	old := win.SelectObject(dst, win.HGDIOBJ(bitmap))
	if old == 0 {
		return err
	}
	defer win.SelectObject(dst, old)
	x, y := int32(box.Min.X), int32(box.Min.Y)
	if scale == 1 {
		if !win.BitBlt(dst, 0, 0, int32(w), int32(h), src, x, y, win.SRCCOPY|win.CAPTUREBLT) {
			return err
		}
	} else {
		if p.fps >= 60 {
			win.SetStretchBltMode(dst, win.COLORONCOLOR)
		} else {
			win.SetStretchBltMode(dst, win.HALFTONE)
			win.SetBrushOrgEx(dst, 0, 0, nil)
		}
		if !win.StretchBlt(dst, 0, 0, int32(w), int32(h), src, x, y, int32(box.Dx()), int32(box.Dy()), win.SRCCOPY|win.CAPTUREBLT) {
			return err
		}
	}
	win.GdiFlush()
	pix := unsafe.Slice((*byte)(ptr), w*h*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i], pix[i+2], pix[i+3] = pix[i+2], pix[i], 255
	}
	img := &image.RGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	if p.quality == 0 {
		return encodeDesktop(buf, img, index, previous)
	}
	buf.Write([]byte{1, index})
	return jpeg.Encode(buf, img, &jpeg.Options{Quality: p.quality})
}

// Desktop frames use tightly packed RGBA. Compare whole rows first, then
// narrow changed rows in 32-pixel blocks to limit the encoded area.
func changedBounds(img *image.RGBA, previous []byte) image.Rectangle {
	if len(previous) != len(img.Pix) {
		return img.Rect
	}
	stride := img.Stride
	var rect image.Rectangle
	for y := 0; y < img.Rect.Dy(); y++ {
		row := img.Pix[y*stride : (y+1)*stride]
		old := previous[y*stride : (y+1)*stride]
		if bytes.Equal(row, old) {
			continue
		}
		lo, hi := 0, stride
		const block = 32 * 4
		for lo+block < hi && bytes.Equal(row[lo:lo+block], old[lo:lo+block]) {
			lo += block
		}
		for hi-block > lo && bytes.Equal(row[hi-block:hi], old[hi-block:hi]) {
			hi -= block
		}
		rect = rect.Union(image.Rect(lo/4, y, hi/4, y+1))
	}
	return rect
}

func encodeDesktop(buf *bytes.Buffer, img *image.RGBA, index byte, previous *[]byte) error {
	r := changedBounds(img, *previous)
	if r.Empty() {
		return nil
	}
	// Type, monitor, full canvas dimensions, then patch origin (big endian).
	header := []byte{3, index}
	for _, v := range []int{img.Rect.Dx(), img.Rect.Dy(), r.Min.X, r.Min.Y} {
		header = binary.BigEndian.AppendUint16(header, uint16(v))
	}
	buf.Write(header)
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(buf, img.SubImage(r)); err != nil {
		return err
	}
	*previous = append((*previous)[:0], img.Pix...)
	return nil
}
