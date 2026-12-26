package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"golang.org/x/sys/windows"
)

// IActivateAudioInterfaceCompletionHandler. Windows holds the callback until
// asynchronous activation is complete, including when a connection closes early.
type activationHandler struct {
	vtable *[4]uintptr
	refs   atomic.Int32
	pin    runtime.Pinner
	done   chan struct{}
}

var completionIID = ole.NewGUID("{41D949AB-9862-444A-80F6-C261334DA5EB}")
var agileIID = ole.NewGUID("{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}")
var activationVTable = [4]uintptr{
	windows.NewCallback(func(h *activationHandler, iid *ole.GUID, out **activationHandler) uintptr {
		if *iid != *ole.IID_IUnknown && *iid != *completionIID && *iid != *agileIID {
			*out = nil
			return 0x80004002 // E_NOINTERFACE
		}
		h.refs.Add(1)
		*out = h
		return 0
	}),
	windows.NewCallback(func(h *activationHandler) uintptr { return uintptr(h.refs.Add(1)) }),
	windows.NewCallback(releaseActivation),
	windows.NewCallback(func(h *activationHandler, operation uintptr) uintptr { close(h.done); return 0 }),
}

func releaseActivation(h *activationHandler) uintptr {
	n := h.refs.Add(-1)
	if n == 0 {
		h.pin.Unpin()
	}
	return uintptr(n)
}

// Capture application audio before endpoint mute, excluding Lanbrd's own
// process tree. Process loopback is available starting at Windows build 20348.
func processLoopback(ctx context.Context) (*wca.IAudioClient, error) {
	if windows.RtlGetVersion().BuildNumber < 20348 {
		return nil, fmt.Errorf("隐私音频需要 Windows 11 或 Windows 版本 20348 及以上")
	}
	activate := windows.NewLazySystemDLL("mmdevapi.dll").NewProc("ActivateAudioInterfaceAsync")
	path, _ := windows.UTF16PtrFromString(`VAD\Process_Loopback`)
	// AUDIOCLIENT_ACTIVATION_PARAMS: PROCESS_LOOPBACK, target PID, EXCLUDE_TREE.
	params := [3]uint32{1, uint32(os.Getpid()), 1}
	variant := struct {
		Type uint64
		Size uintptr
		Data *[3]uint32
	}{65, unsafe.Sizeof(params), &params} // VT_BLOB
	h := &activationHandler{vtable: &activationVTable, done: make(chan struct{})}
	h.pin.Pin(h)
	h.refs.Store(1)
	defer releaseActivation(h)
	var op *ole.IUnknown
	hr, _, _ := activate.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(wca.IID_IAudioClient)), uintptr(unsafe.Pointer(&variant)), uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&op)))
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	defer op.Release()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.done:
	}
	var result uint32
	var client *wca.IAudioClient
	getResult := (*[4]uintptr)(unsafe.Pointer(op.RawVTable))[3]
	hr, _, _ = syscall.SyscallN(getResult, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(&result)), uintptr(unsafe.Pointer(&client)))
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	if result != 0 {
		return nil, ole.NewError(uintptr(result))
	}
	return client, nil
}
