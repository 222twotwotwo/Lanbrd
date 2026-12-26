package main

/*
#cgo CXXFLAGS: -O3 -std=c++17
#cgo LDFLAGS: -static -ld3d11 -ldxgi -lmfplat -lmfuuid -lole32 -luuid -lwinmm
typedef struct Stream Stream;
long streamOpen(Stream**, int,int,int,int,int,int,int,int);
long streamFrame(Stream*, unsigned char*, unsigned long, int, unsigned long*);
void streamClose(Stream*);
*/
import "C"
import (
	"fmt"
	"image"
)

type desktopStream struct {
	ptr  *C.Stream
	buf  []byte
	h264 bool
}

// The caller pins the thread for the entire capture and encoder lifetime.
func openStream(box image.Rectangle, p preset) (*desktopStream, error) {
	scale := p.scale(box)
	w, h := int(float64(box.Dx())*scale), int(float64(box.Dy())*scale)
	bitrate := 0
	fps := p.fps
	if p.quality != 0 {
		fps = 60
		w, h = w&^1, h&^1
		bitrate = min(40000000, max(4500000, w*h*10))
	}
	var ptr *C.Stream
	rc := C.streamOpen(&ptr, C.int(box.Min.X), C.int(box.Min.Y), C.int(box.Dx()), C.int(box.Dy()), C.int(w), C.int(h), C.int(fps), C.int(bitrate))
	if rc < 0 {
		return nil, fmt.Errorf("DXGI/MFT init %#x", uint32(rc))
	}
	return &desktopStream{ptr, make([]byte, 2+w*h*4), bitrate != 0}, nil
}

func (d *desktopStream) close() { C.streamClose(d.ptr) }
func (d *desktopStream) read(force bool) ([]byte, error) {
	var n C.ulong
	var refresh C.int
	if force {
		refresh = 1
	}
	rc := C.streamFrame(d.ptr, (*C.uchar)(&d.buf[2]), C.ulong(len(d.buf)-2), refresh, &n)
	if rc < 0 {
		return nil, fmt.Errorf("DXGI/MFT frame %#x", uint32(rc))
	}
	if n == 0 {
		return nil, nil
	}
	return d.buf[:2+int(n)], nil
}
