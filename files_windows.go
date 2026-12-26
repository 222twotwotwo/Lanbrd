package main

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxFile = 256 << 20

func (h *host) files(w http.ResponseWriter, r *http.Request, s *session) {
	root, err := os.OpenRoot(h.dir)
	if err != nil {
		http.Error(w, "无法打开传输文件夹", 500)
		return
	}
	defer root.Close()
	// Abort in-progress transfers when the host revokes access.
	rc := http.NewResponseController(w)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() {
		defer close(done)
		rc.SetReadDeadline(time.Now())
		rc.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	name := r.URL.Query().Get("name")
	if r.Method == "GET" && name == "" {
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			http.Error(w, "无法读取文件列表", 500)
			return
		}
		names := []string{}
		for _, e := range entries {
			if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") {
				names = append(names, e.Name())
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(names)
		return
	}
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "/:\\") || strings.HasPrefix(name, ".") || strings.TrimRight(name, ". ") != name {
		http.Error(w, "请使用普通文件名", 400)
		return
	}
	switch r.Method {
	case "GET":
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		f, err := root.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, name, info.ModTime(), f)
	case "POST":
		if r.ContentLength > maxFile {
			http.Error(w, "文件超过 256 MB", 413)
			return
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			http.Error(w, "文件已存在或名称无效，请改名后再试", 409)
			return
		}
		_, err = io.Copy(f, http.MaxBytesReader(w, r.Body, maxFile))
		if f.Close() != nil || err != nil || s.ctx.Err() != nil {
			root.Remove(name)
			http.Error(w, "传输中断或文件过大", 400)
			return
		}
		w.WriteHeader(201)
	default:
		w.WriteHeader(405)
	}
}
