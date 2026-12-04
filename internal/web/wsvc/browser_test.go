package wsvc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The Browser tab's routes: before any page the browser is reported as not running and pointing is refused with the
// reason; with a real headless Chromium (skipped where there is none) the person opens a page of 127.0.0.1, the state names
// the tab and who drove it, the live picture is a JPEG, and a pointing answers the message that carries the element and the
// crop.
func TestBrowserRoutes(t *testing.T) {
	bin, findErr := browser.Find("")
	root := project(t, map[string]string{"README.md": "# p\n"})
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := options(t, root, client, model)
	o.Config = config.Defaults()
	o.Config.Tools.BrowserPath = bin
	e := newEnv(t, root, o)

	var st wire.BrowserState
	if w := e.get("/browser", &st); w.Code != http.StatusOK || st.Running || st.Off || len(st.Tabs) != 0 {
		t.Fatalf("state before any page: %d %+v", w.Code, st)
	}
	expect(t, e.post("/browser/point", wire.BrowserPoint{X: 10, Y: 10}, "", nil), http.StatusUnprocessableEntity, "browser")
	expect(t, e.post("/browser/navigate", wire.BrowserNavigate{}, "", nil), http.StatusBadRequest, "bad_request")
	expect(t, e.post("/browser/navigate", wire.BrowserNavigate{URL: "file:///etc/passwd"}, "", nil), http.StatusUnprocessableEntity, "browser")
	expect(t, e.get("/browser/shot", nil), http.StatusNotFound, "no_page")

	if findErr != nil || testing.Short() {
		t.Skipf("no browser for the rest: %v", findErr)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><title>Cart</title><button id="pay" style="position:absolute;left:20px;top:20px;width:120px;height:40px">Pay</button>`))
	}))
	defer page.Close()
	if w := e.post("/browser/navigate", wire.BrowserNavigate{URL: page.URL + "/"}, "", &st); w.Code != http.StatusOK {
		t.Fatalf("navigate: %d %s", w.Code, w.Body)
	}
	if !st.Running || len(st.Tabs) != 1 || st.Tabs[0].Agent != browser.Person || st.Tabs[0].Title != "Cart" || st.Focus != st.Tabs[0].ID {
		t.Fatalf("state after the person's navigation: %+v", st)
	}
	w := e.get("/browser/shot", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.Len() == 0 {
		t.Fatalf("shot: %d %s", w.Code, w.Header())
	}
	var pt wire.BrowserPointed
	if w := e.post("/browser/point", wire.BrowserPoint{X: 50, Y: 30, Note: "make it green"}, "", &pt); w.Code != http.StatusOK {
		t.Fatalf("point: %d %s", w.Code, w.Body)
	}
	for _, want := range []string{"I am pointing at the page", `button "Pay" <button>, selector #pay`, "make it green", "[[image:"} {
		if !strings.Contains(pt.Text, want) {
			t.Fatalf("the pointing message lacks %q:\n%s", want, pt.Text)
		}
	}
}
