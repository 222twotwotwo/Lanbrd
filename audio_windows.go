package main

import (
	"context"
	"log"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/gorilla/websocket"
	"github.com/moutend/go-wca/pkg/wca"
	"github.com/thesyncim/gopus"
)

func defaultOutput() (*wca.IMMDevice, error) {
	var devices *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &devices); err != nil {
		return nil, err
	}
	defer devices.Release()
	var device *wca.IMMDevice
	if err := devices.GetDefaultAudioEndpoint(wca.ERender, wca.EConsole, &device); err != nil {
		return nil, err
	}
	return device, nil
}

// IAudioEndpointVolume::GetMute writes a four-byte Windows BOOL.
func isMuted(volume *wca.IAudioEndpointVolume) (bool, error) {
	var muted int32
	hr, _, _ := syscall.SyscallN(volume.VTable().GetMute, uintptr(unsafe.Pointer(volume)), uintptr(unsafe.Pointer(&muted)))
	if hr != 0 {
		return false, ole.NewError(hr)
	}
	return muted != 0, nil
}

// Remember the original state of each endpoint, including devices that
// become active while the privacy screen is on.
type mutedOutputs map[string]*wca.IAudioEndpointVolume

func (outputs mutedOutputs) restore() {
	for id, v := range outputs {
		if v != nil {
			if err := v.SetMute(false, nil); err != nil {
				log.Print("请检查播放设备的静音状态：", err)
			}
			v.Release()
		}
		delete(outputs, id)
	}
}

func (outputs mutedOutputs) mute() error {
	var devices *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &devices); err != nil {
		return err
	}
	defer devices.Release()
	var list *wca.IMMDeviceCollection
	if err := devices.EnumAudioEndpoints(wca.ERender, wca.DEVICE_STATE_ACTIVE, &list); err != nil {
		return err
	}
	defer list.Release()
	var count uint32
	if err := list.GetCount(&count); err != nil {
		return err
	}
	for i := uint32(0); i < count; i++ {
		var device *wca.IMMDevice
		if err := list.Item(i, &device); err != nil {
			return err
		}
		var id string
		if err := device.GetId(&id); err != nil {
			device.Release()
			return err
		}
		var v *wca.IAudioEndpointVolume
		err := device.Activate(wca.IID_IAudioEndpointVolume, wca.CLSCTX_ALL, nil, &v)
		device.Release()
		if err != nil {
			return err
		}
		muted, err := isMuted(v)
		if err != nil {
			v.Release()
			return err
		}
		if !muted {
			if err := v.SetMute(true, nil); err != nil {
				v.Release()
				return err
			}
		}
		prior, known := outputs[id]
		if known && prior != nil {
			prior.Release()
		}
		if (!known && muted) || (known && prior == nil) {
			outputs[id] = nil
			v.Release()
		} else {
			outputs[id] = v
		}
	}
	return nil
}

// WASAPI loopback records playback, never the microphone.
// Request stereo PCM so Windows handles device format conversion.
func (s *session) audio(ctx context.Context, privacy bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil && err.(*ole.OleError).Code() != 1 {
		return err
	}
	defer ole.CoUninitialize()
	var client *wca.IAudioClient
	if privacy {
		start, cancel := context.WithTimeout(ctx, 5*time.Second)
		var err error
		client, err = processLoopback(start)
		cancel()
		if err != nil {
			return err
		}
	} else {
		device, err := defaultOutput()
		if err != nil {
			return err
		}
		defer device.Release()
		if err := device.Activate(wca.IID_IAudioClient, wca.CLSCTX_ALL, nil, &client); err != nil {
			return err
		}
	}
	defer client.Release()
	format := wca.WAVEFORMATEX{WFormatTag: 1, NChannels: 2, NSamplesPerSec: 48000, NAvgBytesPerSec: 192000, NBlockAlign: 4, WBitsPerSample: 16}
	const flags = wca.AUDCLNT_STREAMFLAGS_LOOPBACK | wca.AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | wca.AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY
	if err := client.Initialize(wca.AUDCLNT_SHAREMODE_SHARED, flags, 1000000, 0, &format, nil); err != nil {
		return err
	}
	var capture *wca.IAudioCaptureClient
	if err := client.GetService(wca.IID_IAudioCaptureClient, &capture); err != nil {
		return err
	}
	defer capture.Release()
	if err := client.Start(); err != nil {
		return err
	}
	defer client.Stop()
	var encoder *gopus.Encoder
	if s.opus.Load() {
		var err error
		encoder, err = gopus.NewEncoder(gopus.EncoderConfig{SampleRate: 48000, Channels: 2, Application: gopus.ApplicationAudio})
		if err != nil || encoder.SetFrameSize(480) != nil || encoder.SetBitrate(128000) != nil || encoder.SetComplexity(5) != nil {
			s.opus.Store(false)
		}
	}
	var pending [960]int16
	var compressed [1277]byte
	compressed[0] = 5
	used := 0
	var pcm []byte
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		for ctx.Err() == nil {
			var count, state uint32
			var data *byte
			if err := capture.GetNextPacketSize(&count); err != nil {
				return err
			}
			if count == 0 {
				break
			}
			if err := capture.GetBuffer(&data, &count, &state, nil, nil); err != nil {
				return err
			}
			size := 2 + 4*int(count)
			if cap(pcm) < size {
				pcm = make([]byte, size)
			}
			packet := pcm[:size]
			packet[0] = 2
			if state&wca.AUDCLNT_BUFFERFLAGS_SILENT == 0 && data != nil {
				copy(packet[2:], unsafe.Slice(data, 4*int(count)))
			} else {
				clear(packet[2:])
			}
			if err := capture.ReleaseBuffer(count); err != nil {
				return err
			}
			if !s.opus.Load() {
				s.send(websocket.BinaryMessage, packet)
				continue
			}
			// WASAPI may split a 10 ms Opus frame across several buffers.
			samples := unsafe.Slice((*int16)(unsafe.Pointer(&packet[2])), 2*int(count))
			for len(samples) > 0 {
				n := copy(pending[used:], samples)
				used += n
				samples = samples[n:]
				if used == len(pending) {
					n, err := encoder.EncodeInt16(pending[:], compressed[2:])
					if err != nil {
						s.opus.Store(false)
						break
					}
					s.send(websocket.BinaryMessage, compressed[:2+n])
					used = 0
				}
			}
		}
	}
}
