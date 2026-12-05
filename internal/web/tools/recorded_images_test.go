package tools

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// A recorded session's pictures (attached by a person, returned by a tool) are served to its replayed or followed tab from the
// session's own blob store: a picture is served as itself, a blob that is not a picture, a missing one and a ref that is not a hash
// are 404, an id that is not a session's is 400, and a session without a blob store gets none (nothing is created for it).
func TestRecordedSessionsServeTheirPictures(t *testing.T) {
	rg := newRig(t, nil)
	dir := rg.session(sidOld, time.Hour, "look")
	rg.session(sidNew, time.Hour, "none")
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	pic, err := blobs.Put(png)
	if err != nil {
		t.Fatal(err)
	}
	txt, err := blobs.Put([]byte("not a picture"))
	if err != nil {
		t.Fatal(err)
	}
	w := rg.do(req{method: "GET", path: "/api/recorded/" + sidOld + "/images/" + string(pic)})
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.Len() != len(png) {
		t.Fatalf("the picture: %d %q %d bytes", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	for path, want := range map[string]int{
		"/api/recorded/" + sidOld + "/images/" + string(txt):                                                        http.StatusNotFound,
		"/api/recorded/" + sidOld + "/images/" + "0000000000000000000000000000000000000000000000000000000000000000": http.StatusNotFound,
		"/api/recorded/" + sidOld + "/images/nothash":                                                               http.StatusNotFound,
		"/api/recorded/not-an-id/images/" + string(pic):                                                             http.StatusBadRequest,
		"/api/recorded/" + sidNew + "/images/" + string(pic):                                                        http.StatusNotFound,
	} {
		if w := rg.do(req{method: "GET", path: path}); w.Code != want {
			t.Errorf("GET %s: %d, want %d", path, w.Code, want)
		}
	}
	if _, err := os.Stat(filepath.Join(rg.state, "sessions", sidNew, "blobs")); err == nil {
		t.Error("asking a session without a blob store made one")
	}
}
