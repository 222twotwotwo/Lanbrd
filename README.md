# Lanbrd · Remote desktop for Windows over LAN

**English** · [简体中文](README.zh-CN.md)

[![Windows CI](https://github.com/222twotwotwo/Lanbrd/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/222twotwotwo/Lanbrd/actions/workflows/ci.yml)
[![MIT License](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

Control a Windows desktop from a phone or computer on the same local network. Run Lanbrd on the Windows PC and open the link in your browser. You can stream video and audio, switch monitors, use touchpad gestures, share clipboard text, and transfer files in both directions.

**[Download for Windows x64](https://github.com/222twotwotwo/Lanbrd/releases/latest)** · [Connect](#connect) · [Troubleshooting](#troubleshooting-and-limitations) · [Contribute](CONTRIBUTING.md)

## Download and setup

1. On the host PC, sign in to Windows 10 or 11 (x64). Keep the PC awake with the desktop visible. On the device you’ll control it from, use a modern browser with WebSocket, Canvas, and Web Audio support.
2. Download `Lanbrd-windows-amd64.zip` and `SHA256SUMS.txt` from [Releases](https://github.com/222twotwotwo/Lanbrd/releases/latest). In the download folder, run the following command in PowerShell. Compare the hash with the one in `SHA256SUMS.txt` before extracting the ZIP.

   ```powershell
   Get-FileHash .\Lanbrd-windows-amd64.zip -Algorithm SHA256
   ```

> [!WARNING]
> Use Lanbrd only on trusted networks and devices you have permission to control. Anyone with the full link or QR code can control the PC without further approval. Keep screenshots of the host window private. If you suspect the link has leaked, quit Lanbrd immediately and restart it to generate a new key.

## Connect

The host and browser interfaces are in Chinese. This guide includes the on-screen labels alongside their English meanings.

1. Run `Lanbrd.exe` from the extracted folder on the host. A window shows the control link, QR code, and certificate fingerprint. Lanbrd uses TCP port 47990 by default and picks a free port if it’s busy. If the PC has multiple network adapters, select **切换网卡** (Switch adapter) to display another address. Restart Lanbrd after network changes.
2. On a phone or computer on the same subnet, scan the QR code or use **复制地址** (Copy address) to copy the full link, including the key after `#`. The link looks like `https://host-ip:port/#random-key`.
3. Lanbrd generates a temporary self-signed certificate each time it starts. If your browser warns about the certificate, compare its SHA-256 fingerprint with the one in the host window. Stop if you can’t verify a match. Keep browser security checks enabled and avoid installing a root certificate.
4. Opening the full link connects you automatically. The IP address and port alone are insufficient. Only one device can control the host at a time.
5. Disconnect from either device or press **Ctrl + Alt + F12** on the host. If the shortcut is unavailable, use the button in the host window. The same link still works after you disconnect. Close the host window to stop the service. Restarting it invalidates the previous link.

## Controls

The browser draws the pointer locally so it moves immediately. The host sends position corrections, and the browser ignores stale replies. Common pointer shapes include the arrow, hand, text cursor, crosshair, and resize handles. Custom pointers appear as arrows. When a game hides the system pointer, the browser hides it too. In-game crosshairs, click results, and dragged windows update with the video stream.

| Task | How to use it |
| --- | --- |
| Mouse and keyboard | Move the mouse to position the host pointer. Clicks land at its current location. You can left-click, right-click, drag, scroll, and use a physical keyboard. Under **工具** (Tools), choose **锁定鼠标** (Lock pointer) to keep the pointer inside the browser. The browser or OS may intercept some shortcuts. |
| Phone orientation | The controls use landscape mode. Tap **全屏** (Full screen) to request landscape lock. If the browser can’t lock orientation or the phone is locked to portrait, the page rotates clockwise. Hold the phone with its top edge to your left. The toolbar is on the left, with typing and mouse buttons on the right. |
| Touchpad | Swipe with one finger to move the pointer. Tap to left-click at the pointer or tap **右键** to right-click. To drag, position the pointer, then hold anywhere on the desktop or its margins for about 0.42 seconds. Slide when the left button lights up and lift to drop. You can also hold **左键** (Left button) and swipe with another finger. Swipe vertically with two fingers to scroll, or pan when zoomed in. |
| Text and clipboard | Type or paste text in Tools. **键入文字** (Type text) sends up to 4 KB to the focused field. **读取主机** (Read from host) copies the host clipboard into the panel. **写入主机** (Write to host) replaces the host clipboard text. Clipboard transfers support up to 64 KB. |
| File transfers | Open `%USERPROFILE%\Lanbrd Transfers` from the host window. Place files directly in that folder. In Tools, select **刷新** (Refresh) to list downloads, or upload one file at a time, up to 256 MB each. Lanbrd preserves existing files with the same name. Uploaded files remain on the host and are visible to future sessions. |
| Multiple monitors | In Tools, choose a display detected at connection time. Reconnect if you add, remove, or replace a display. |
| Games | Select **游戏** (Game) for the Smooth preset. Switch to Balanced or HD in Tools for small text. The page remembers desktop and game presets separately while open. On a phone, swipe to look around and use the on-screen controls for WASD, Shift, E, R, Space, and mouse buttons. On a computer, lock the pointer for relative movement and press Esc to release it. |
| Audio | Select **声音** (Sound) to listen to the host’s default playback device. Audio is off by default. Lanbrd prefers 48 kHz stereo Opus at 128 kbps with 10 ms packets and falls back to 16-bit stereo PCM if decoding is unavailable. Toggle sound off and on after changing output devices. |
| Privacy screen | Select **工具 → 开启隐私屏保** (Tools → Enable privacy screen). A centered image fills each host display without stretching or text overlays. Local playback is muted while the remote device can still see the desktop and receive audio. The screen and mute remain active after disconnecting. |
| Zoom | Tools shows the stream resolution and active codecs. **适应窗口** (Fit to window) shows the whole desktop. Choose **1:1 像素** (Actual pixels) or **2 倍放大** (2× zoom) for small text. Pan with two fingers or use the scrollbars. Switch back to Fit to window to restore two-finger scrolling. |

### Video quality

Choose a preset in **工具** (Tools). Lossless is the desktop default. When the desktop stops changing, Lanbrd pauses frame updates and displays **静止** (Idle).

| Preset | Resolution limit | Frame rate limit | Fallback |
| --- | --- | --- | --- |
| 原画 · 无损 (Lossless) | Native resolution | 30 updates/s | Lossless PNG |
| 流畅 (Smooth) | 1280 px on the longer side | 60 fps with hardware H.264 | JPEG at 60 fps |
| 均衡 (Balanced) | 1600 px on the longer side | 60 fps with hardware H.264 | JPEG at 30 fps |
| 高清 (HD) | 2560 px on the longer side | 60 fps with hardware H.264 | JPEG at 25 fps |

Actual frame rates depend on both devices and the network. The round-trip time in the toolbar excludes the full cost of capture, encoding, decoding, and display.

## Privacy screen

The privacy screen is off by default. The image is built into the executable. Lanbrd requires **Ctrl + Alt + F12** to be available for emergency recovery. If another app owns the shortcut, you won’t be able to enable the privacy screen.

- **Before you start**, wait for **主机已显示屏保并静音** (Host screen covered and audio muted) on the remote device.
- **If the connection drops**, the browser closes, or you disconnect, streaming stops while the host stays covered and muted. Reconnect to see its current state. Select **声音** to resume listening. The browser’s audio switch leaves the host mute setting unchanged.
- **To recover at the host**, press Enter twice within 600 ms on the physical keyboard or press **Ctrl + Alt + F12**. This uncovers the desktop, restores each device’s previous mute state, and disconnects the remote session. Holding Enter or sending Enter from the browser won’t trigger recovery.
- **To keep the session open**, select **隐私 → 关闭隐私屏保** (Privacy → Disable privacy screen) in the browser. Quitting the host normally also restores the desktop and audio. If you force the process to stop, you may need to unmute audio manually.

Listening in privacy mode requires Windows 11 or a system with process audio loopback support (build 20348 or later). Capture excludes protected audio and Lanbrd’s own process tree. If audio capture fails, the privacy screen stays on.

The overlay leaves Windows screensaver settings unchanged. Remote pointer movement won’t dismiss it. The overlay handles only the local Enter gesture, so other local input may still reach the desktop. UAC prompts, the lock screen, exclusive full-screen apps, and other topmost windows may remain visible. Avoid changing displays, connecting or disconnecting audio devices, or manually unmuting the host in privacy mode. A new playback device may briefly produce sound before the next check.

## Streaming and performance

- **Network.** Lanbrd serves the page and files over HTTPS. Two secure WebSocket connections (WSS over TCP) share the same port. One carries video and requires the current session token. The other carries audio, controls, and pointer corrections. Lanbrd uses no WebRTC, UDP ports, or cloud relay.
- **Video.** The host prefers DXGI Desktop Duplication. Lossless mode sends changed regions as native-resolution PNGs. Other presets use D3D11 for scaling and color conversion, Windows Media Foundation for hardware H.264 encoding, and WebCodecs in the browser for decoding. Lanbrd skips duplicate frames and allows up to two frames awaiting display confirmation. Rotated displays, unsupported drivers, or codec failures can trigger a fallback to GDI capture and PNG or JPEG.
- **Audio.** WASAPI loopback captures system audio. Opus packets carry about 10 ms each. Web Audio starts with a 25 ms buffer and skips queued audio if the backlog exceeds 80 ms. The host serves the gopus license at `/gopus-license.txt`.
- **Input.** Pointer movement uses 9-byte binary messages. If the send queue backs up, the browser briefly combines movements in the same direction and sends pending motion before clicks, key presses, or releases. TCP retransmissions can still add latency. For games, try Ethernet or 5 GHz Wi-Fi and a borderless window.

## Troubleshooting and limitations

- **Can’t connect?** The host listens only on private IPv4 addresses and checks the requesting subnet and destination address. VPNs and virtual adapters can also have private addresses. Choose an address on the same subnet as the browser device. Closing the app stops all listeners. Never forward the port to the public internet.
- **Works only on the host?** Check for Wi-Fi guest isolation, VPN or proxy routing, and Windows Firewall rules for the exact copy of `Lanbrd.exe` you’re running. A public network profile may block access. Keep the firewall enabled. Only switch to a private profile on a trusted home or work network.
- **Missing video or input?** Lanbrd can’t control the UAC secure desktop, sign in from the lock screen, or capture protected video. Exclusive full-screen apps, protected games, and elevated windows may block capture or input.
- **Scope.** Lanbrd supports desktop control and basic game streaming on a LAN. It installs no drivers, background services, or startup entries. Native gamepad passthrough, NAT traversal, and Wake-on-LAN are unavailable.

## Build and test from source

Use Windows x64, Go 1.27.4 or later, and MinGW-w64 GCC/G++ with C++17 support. Windows N editions require the Media Feature Pack. The executable embeds the web assets, so building it requires no Node.js installation.

```powershell
$env:CGO_ENABLED = "1"
go run .
go test ./...
go vet ./...
go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist\Lanbrd.exe .
```

Close the host window after trying `go run .` to continue with the remaining commands.

The optional desktop tests capture the desktop and default playback audio over a local loopback connection for about two seconds. They save no audio or video files. Play some audio during the test if you want to check sound capture.

```powershell
$env:LANBRD_TEST = "1"
go test -run 'Test(Local|Split)Desktop' -count=1 -v
Remove-Item Env:LANBRD_TEST
```

The optional privacy test briefly covers the displays and mutes audio. It checks persistence after disconnecting, state synchronization on reconnect, and recovery when disabling privacy mode or exiting normally.

```powershell
$env:LANBRD_PRIVACY_TEST = "1"
go test -run TestPrivacyRestore -count=1 -v
Remove-Item Env:LANBRD_PRIVACY_TEST
```

## Contributing and license

[Report a bug or suggest a feature](https://github.com/222twotwotwo/Lanbrd/issues/new/choose). Before submitting a pull request, read the [contribution guide](CONTRIBUTING.md) and [code of conduct](CODE_OF_CONDUCT.md). Please report security and privacy concerns privately as described in the [security policy](SECURITY.md).

Lanbrd is available under the [MIT License](LICENSE). Third-party components retain their own licenses. Each release includes `THIRD_PARTY_NOTICES.txt` with the licenses for the Go standard library and the Go modules used in the build.
