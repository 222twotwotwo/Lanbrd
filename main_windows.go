package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

//go:embed web/*
var assets embed.FS

type endpoint struct {
	network  *net.IPNet
	listener net.Listener
	url      string
	qr       *ui.Bitmap
}

func listenLAN(linkKey string) []endpoint {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		log.Fatal(err)
	}
	var result []endpoint
	for _, addr := range addrs {
		n, ok := addr.(*net.IPNet)
		if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() {
			continue
		}
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: n.IP, Port: 47990})
		if err != nil {
			l, err = net.ListenTCP("tcp4", &net.TCPAddr{IP: n.IP})
		}
		if err != nil {
			log.Print(err)
			continue
		}
		url := "https://" + l.Addr().String() + "/#" + linkKey
		code, _ := qrcode.New(url, qrcode.Medium)
		result = append(result, endpoint{n, l, url, ui.NewBitmap(code.Image(256)).Pixelated()})
	}
	return result
}

func certificate(ends []endpoint) (tls.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, e := range ends {
		cert.IPAddresses = append(cert.IPAddresses, e.network.IP)
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, fmt.Sprintf("%X", sha256.Sum256(der)), err
}

func (e endpoint) serve(h *host, cert tls.Certificate) {
	server := http.Server{
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			if !e.network.Contains(net.ParseIP(ip)) || r.Host != e.listener.Addr().String() {
				http.Error(w, "仅限本地子网", 403)
				return
			}
			h.ServeHTTP(w, r)
		}),
	}
	if err := server.ServeTLS(e.listener, "", ""); err != nil {
		log.Print(err)
	}
}

func main() {
	mygo.App.SetName("Lanbrd")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	linkKey := rand.Text()
	ends := listenLAN(linkKey)
	cert, fingerprint, err := certificate(ends)
	if err != nil {
		log.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	h := &host{dir: filepath.Join(home, "Lanbrd Transfers"), linkKey: linkKey}
	if err = os.MkdirAll(h.dir, 0700); err != nil {
		log.Fatal(err)
	}

	mygo.App.WhenReady(func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
		go func() { <-quit; h.disconnect(); mygo.App.Quit() }()
		index := 0
		copied := false
		shortcut := mygo.GlobalShortcut.Register("Ctrl+Alt+F12", h.disconnect) == nil
		h.privacyAvailable = shortcut
		view := func(c *ui.Context) {
			t := *ui.DarkTheme()
			t.Background = ui.Hex("#0c1020")
			t.Surface = ui.Hex("#252d49")
			t.Accent = ui.Hex("#a5b4ff")
			t.AccentText = t.Background
			t.Radius = 9
			t.FontSize = 14
			c.SetTheme(&t)
			muted := ui.Hex("#acb8d3")
			green := ui.Hex("#68e2bf")
			s := h.status()
			ui.Scroll(c).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(26).Gap(18).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
						ui.Text(c, "Lanbrd").Bold().FontSize(28)
						ui.Text(c, "LAN  /  REMOTE").LetterSpacing(1.8).FontSize(11).TextColor(t.Accent).Grow(1)
						label := "等待连接"
						if s != nil {
							label = "正在共享桌面"
						}
						if h.private() {
							label = "隐私屏保 · 本机静音"
						}
						if len(ends) == 0 {
							label = "未连接局域网"
						}
						ui.Text(c, label).TextColor(green).Bold()
					})
					if len(ends) == 0 {
						ui.Text(c, "请连接 Wi-Fi 或有线局域网，然后重新启动 Lanbrd。")
						return
					}
					e := ends[index]
					ui.Row(c).FillWidth().Background(ui.Hex("#171e34")).Radius(16).Padding(18).Gap(20).AlignItems(ui.Center).Children(func() {
						ui.Image(c, e.qr).Size(156, 156).Radius(8)
						ui.Column(c).Gap(12).Grow(1).Children(func() {
							ui.Text(c, "专属控制链接").TextColor(muted)
							ui.Text(c, e.url).FontSize(15).Bold().Selectable().Wrap()
							ui.Row(c).Gap(8).Children(func() {
								label := "复制地址"
								if copied {
									label = "已复制"
								}
								if ui.PrimaryButton(c, label).Clicked() {
									mygo.Clipboard.WriteText(e.url)
									copied = true
								}
								if len(ends) > 1 && ui.Button(c, "切换网卡").Clicked() {
									index = (index + 1) % len(ends)
									copied = false
								}
							})
							ui.Text(c, "同一局域网内扫码或用浏览器打开").TextColor(muted).FontSize(13)
						})
					})
					ui.Column(c).FillWidth().Gap(12).Background(ui.Hex("#171e34")).Radius(16).Padding(18).Children(func() {
						if s == nil {
							ui.Text(c, "持链接即可控制，无需本机确认").FontSize(17).Bold()
							ui.Text(c, "请保管好链接和二维码。持有者可控制桌面、收听声音、读写剪贴板和传输文件。重启程序后旧链接失效。").TextColor(muted).Wrap()
						} else {
							ui.Text(c, s.ip+" 正在控制这台电脑").Bold().FontSize(17).TextColor(green)
							if ui.PrimaryButton(c, "立即断开").Clicked() {
								h.disconnect()
							}
						}
					})
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						tip := "关闭窗口立即停止服务"
						if shortcut {
							tip = "屏保时双按 Enter 恢复，Ctrl + Alt + F12 断开并恢复"
						}
						ui.Text(c, tip).TextColor(muted).Grow(1)
						if ui.Button(c, "打开传输文件夹").Clicked() {
							mygo.Shell.OpenPath(h.dir)
						}
					})
					ui.Column(c).Gap(5).Children(func() {
						ui.Text(c, "首次连接请核对自签名证书的 SHA-256 指纹").TextColor(muted).FontSize(13)
						ui.Text(c, fingerprint).FontSize(12).TextColor(muted).Selectable().Wrap()
					})
				})
			})
		}
		w := mygo.NewWindow(mygo.WindowOptions{Title: "Lanbrd · 局域网远程桌面", Width: 620, Height: 580, MinWidth: 580, MinHeight: 500, BackgroundColor: "#0c1020", Content: ui.View(view)})
		h.refresh = func() { mygo.RunOnMain(w.Invalidate) }
		w.OnClosed(func() { h.disconnect(); mygo.App.Quit() })
		for _, e := range ends {
			fmt.Println("局域网控制地址", e.url)
			go e.serve(h, cert)
		}
		if len(ends) == 0 {
			fmt.Println("未找到局域网 IPv4 地址")
		}
	})
	err = mygo.App.Run()
	h.shutdown()
	if err != nil {
		log.Fatal(err)
	}
}
