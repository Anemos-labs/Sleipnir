package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// fileServer serves the files of the project's directories to the browser on a loopback port. Each directory is reached under
// a random prefix, so a page or a process that does not know it reads nothing; a path is served only when it stays inside its
// directory with every link followed, and never a name that starts with a dot (.git, .env).
type fileServer struct {
	ln   net.Listener
	srv  *http.Server
	base string // http://127.0.0.1:PORT

	mu    sync.Mutex
	roots map[string]string // prefix -> directory (resolved)
	byDir map[string]string // directory -> prefix
}

// startFiles opens the file server.
func startFiles() (*fileServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	fs := &fileServer{ln: ln, base: "http://" + ln.Addr().String(), roots: map[string]string{}, byDir: map[string]string{}}
	fs.srv = &http.Server{Handler: fs, ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 60 * time.Second}
	go func() { _ = fs.srv.Serve(ln) }()
	return fs, nil
}

// close stops the server.
func (fs *fileServer) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = fs.srv.Shutdown(ctx)
}

// prefix returns the random prefix of a directory, making one the first time.
func (fs *fileServer) prefix(dir string) string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if p, ok := fs.byDir[dir]; ok {
		return p
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	p := hex.EncodeToString(b[:])
	fs.roots[p], fs.byDir[dir] = dir, p
	return p
}

// ServeHTTP serves GET and HEAD of a file under one of the directories: /PREFIX/path/in/it. A directory serves its
// index.html.
func (fs *fileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "only GET and HEAD", http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	prefix, rest, _ := strings.Cut(p, "/")
	fs.mu.Lock()
	dir := fs.roots[prefix]
	fs.mu.Unlock()
	if dir == "" {
		http.NotFound(w, r)
		return
	}
	full, err := confine(dir, rest)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if fi, err := os.Stat(full); err == nil && fi.IsDir() {
		if full, err = confine(dir, path.Join(rest, "index.html")); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// confine resolves rel (slash-separated) under dir and returns the file it names when it stays inside dir with every link
// followed and no part of it starts with a dot.
func confine(dir, rel string) (string, error) {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return "", errors.New("hidden")
		}
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if !within(dir, real) {
		return "", errors.New("outside")
	}
	return real, nil
}

// within reports whether p is dir or below it (both resolved).
func within(dir, p string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}

// FileURL returns the address the browser opens file at: file must be inside one of dirs (the agent's working directory, the
// project), with links followed and no part of its path below the directory starting with a dot.
func (m *Manager) FileURL(file string, dirs ...string) (string, error) {
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return "", fmt.Errorf("%s cannot be opened: %w", file, err)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		rd, err := filepath.EvalSymlinks(d)
		if err != nil || !within(rd, real) {
			continue
		}
		rel, _ := filepath.Rel(rd, real)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		if _, err := confine(rd, rel); err != nil {
			return "", fmt.Errorf("%s cannot be opened in the browser: a hidden file or directory (a name starting with a dot) is never served", file)
		}
		fs, err := m.fileServer()
		if err != nil {
			return "", err
		}
		segs := strings.Split(rel, "/")
		for i, s := range segs {
			segs[i] = url.PathEscape(s)
		}
		return fs.base + "/" + fs.prefix(rd) + "/" + strings.Join(segs, "/"), nil
	}
	return "", fmt.Errorf("%s is outside the project: the browser opens the project's own files only", file)
}

// fileServer returns the manager's file server, starting it the first time.
func (m *Manager) fileServer() (*fileServer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errClosed
	}
	if m.files == nil {
		fs, err := startFiles()
		if err != nil {
			return nil, err
		}
		m.files = fs
	}
	return m.files, nil
}

// ownsFile reports whether u is an address of the manager's file server under one of its prefixes.
func (m *Manager) ownsFile(u *url.URL) bool {
	m.mu.Lock()
	fs := m.files
	m.mu.Unlock()
	if fs == nil || u.Scheme != "http" || "http://"+u.Host != fs.base {
		return false
	}
	prefix, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.roots[prefix] != ""
}
