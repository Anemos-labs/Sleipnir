// Package preview serves the frames of `sleipnir web` that run what the page itself must not: the diagram frame, a document that
// draws mermaid diagrams for the page's previews and for the diagrams agents write, and the widget frame, a document that runs an
// interactive view an agent wrote (a widget block of its answer).
//
// Mermaid is a large third-party renderer, so it never runs in the page. The frame (GET /api/preview/mermaid) is served with a
// policy that makes it a sandboxed document of an opaque origin: its scripts run, but it cannot read the page, the cookie or the
// API (a request from it is cross-site, which the server refuses), it loads nothing, and only this server's page may frame it.
// Its only scripts are inline and named by their hashes: the vendored mermaid build (mermaid/, MIT, see mermaid/LICENSE) and the
// driver (frame.js) that answers the page's messages with SVG text. The page shows that SVG as an image, where nothing runs.
package preview

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/web"
)

// MermaidVersion is the release of @mermaid-js/tiny that mermaid/mermaid.tiny.js.gz holds.
const MermaidVersion = "12.2.0"

//go:embed mermaid/mermaid.tiny.js.gz
var mermaidGz []byte

//go:embed frame.js
var driver string

//go:embed widget.js
var widgetDriver string

// widgetPolicy is the policy of the widget frame. A view an agent wrote has scripts of its own, inline and not known in advance, so the
// frame allows inline scripts; everything else is closed: it loads nothing (no script, style sheet, font or picture from any address,
// only data: and blob: pictures it makes), connects nowhere, submits no form, is framed by this origin only, and is sandboxed with
// scripts allowed and no origin, so it cannot read the page, its cookie or the API. The page's own policy (frame-src 'self') keeps the
// frame from being navigated to another site, the one channel the sandbox leaves.
const widgetPolicy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; " +
	"frame-ancestors 'self'; form-action 'none'; base-uri 'none'; sandbox allow-scripts"

// widgetHTML is the widget frame's document: an empty page and its driver.
var widgetHTML = []byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width\"><title>interactive view</title></head><body><script>" +
	widgetDriver + "</script></body></html>")

// Register adds GET /api/preview/mermaid, the diagram frame, to srv.
func Register(srv *web.Server) {
	srv.HandleFunc("GET /api/preview/mermaid", handleFrame, web.RouteOpts{})
	srv.HandleFunc("GET /api/preview/widget", handleWidget, web.RouteOpts{})
}

// frame is the document, built once: its bytes, the same gzip-compressed, and its policy.
type frame struct {
	html, gz []byte
	policy   string
	err      error
}

var (
	frameOnce sync.Once
	built     frame
)

// buildFrame puts the renderer and the driver into one document and names both scripts in its policy by their hashes.
func buildFrame() frame {
	zr, err := gzip.NewReader(bytes.NewReader(mermaidGz))
	if err != nil {
		return frame{err: err}
	}
	lib, err := io.ReadAll(zr)
	if err != nil {
		return frame{err: err}
	}
	var b bytes.Buffer
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>diagram</title></head><body><script>")
	b.Write(lib)
	b.WriteString("</script><script>")
	b.WriteString(driver)
	b.WriteString("</script></body></html>")
	var z bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
	_, _ = zw.Write(b.Bytes())
	if err := zw.Close(); err != nil {
		return frame{err: err}
	}
	return frame{html: b.Bytes(), gz: z.Bytes(), policy: framePolicy(string(lib), driver)}
}

// framePolicy is the policy of the frame: the two scripts by hash, inline styles (mermaid styles the SVG it draws with a style
// element), data: images, nothing loaded from anywhere, framed by this origin only, sandboxed with scripts allowed and no origin.
func framePolicy(scripts ...string) string {
	var hs []string
	for _, s := range scripts {
		sum := sha256.Sum256([]byte(s))
		hs = append(hs, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return "default-src 'none'; script-src " + strings.Join(hs, " ") + "; style-src 'unsafe-inline'; img-src data:; " +
		"frame-ancestors 'self'; form-action 'none'; base-uri 'none'; sandbox allow-scripts"
}

// handleFrame serves the diagram frame, compressed when the browser accepts gzip.
func handleFrame(w http.ResponseWriter, r *http.Request) {
	frameOnce.Do(func() { built = buildFrame() })
	if built.err != nil {
		web.Error(w, http.StatusInternalServerError, "internal", "the diagram renderer could not be read")
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", built.policy)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("Vary", "Accept-Encoding")
	body := built.html
	if acceptsGzip(r.Header.Get("Accept-Encoding")) {
		h.Set("Content-Encoding", "gzip")
		body = built.gz
	}
	_, _ = w.Write(body)
}

// handleWidget serves the widget frame.
func handleWidget(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", widgetPolicy)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(widgetHTML)
}

// acceptsGzip reports whether an Accept-Encoding value lists gzip without refusing it (q=0).
func acceptsGzip(v string) bool {
	for _, part := range strings.Split(v, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			q := strings.ReplaceAll(strings.TrimSpace(params), " ", "")
			return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
		}
	}
	return false
}
