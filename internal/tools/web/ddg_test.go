package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ddgPage is a results page in the markup of DuckDuckGo's HTML endpoint: two web results whose links go through its redirect, an
// ad through its ad endpoint, and a result without a snippet.
const ddgPage = `<html><body>
<div class="result results_links results_links_deep web-result ">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fpkg.go.dev%2Fgolang.org%2Fx%2Fmod%2Fsemver&amp;rut=abc">semver package - <b>golang.org/x/mod</b>/semver</a></h2>
  <a class="result__snippet" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fpkg.go.dev%2Fgolang.org%2Fx%2Fmod%2Fsemver">Package semver implements comparison of <b>semantic</b> version strings &amp; more.</a>
</div>
<div class="result results_links results_links_deep result--ad">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="https://duckduckgo.com/y.js?ad_domain=example.com&amp;u3=x">Buy versions</a></h2>
  <a class="result__snippet" href="https://duckduckgo.com/y.js?u3=x">An advertisement.</a>
</div>
<div class="result results_links results_links_deep web-result ">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgithub.com%2FMasterminds%2Fsemver&amp;rut=def">Masterminds/semver: Work with Semantic Versions in Go</a></h2>
  <a class="result__snippet" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgithub.com%2FMasterminds%2Fsemver">The semver package provides the ability to work with Semantic Versions in Go.</a>
</div>
<div class="result results_links results_links_deep web-result ">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=javascript%3Aalert(1)">A link that is not the web</a></h2>
</div>
<div class="result results_links results_links_deep web-result ">
  <h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fdocs">No snippet</a></h2>
</div>
</body></html>`

// The results of the page are read in order, with their real addresses: the redirect is undone, the ad and a non-web link are
// dropped, markup and entities leave the titles and snippets, and max is honoured.
func TestDuckDuckGoParsesTheResultsPage(t *testing.T) {
	got := parseDuckDuckGo(ddgPage, 0)
	want := []SearchResult{
		{Title: "semver package - golang.org/x/mod/semver", URL: "https://pkg.go.dev/golang.org/x/mod/semver", Snippet: "Package semver implements comparison of semantic version strings & more."},
		{Title: "Masterminds/semver: Work with Semantic Versions in Go", URL: "https://github.com/Masterminds/semver", Snippet: "The semver package provides the ability to work with Semantic Versions in Go."},
		{Title: "No snippet", URL: "https://example.org/docs"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d results: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("result %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if two := parseDuckDuckGo(ddgPage, 2); len(two) != 2 {
		t.Fatalf("max 2 gave %d", len(two))
	}
	if none := parseDuckDuckGo("<html>a page of another shape</html>", 5); len(none) != 0 {
		t.Fatalf("an unknown page gave results: %+v", none)
	}
}

// The backend sends the query, and an answer that is not a success is an error the model can read.
func TestDuckDuckGoBackend(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("q")
		if asked == "fail" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(ddgPage))
	}))
	defer srv.Close()
	d := &DuckDuckGo{Endpoint: srv.URL + "/html/", Client: srv.Client()}
	res, err := d.Search(context.Background(), "go semver library", 5)
	if err != nil || asked != "go semver library" || len(res) != 3 {
		t.Fatalf("search: %v %q %d", err, asked, len(res))
	}
	if _, err := d.Search(context.Background(), "fail", 5); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("a 429 should say rate limit: %v", err)
	}
}

// Without a key the keyless backend searches; SLEIPNIR_WEB_SEARCH=off leaves web_search out.
func TestBackendFromEnvFallsBackToDuckDuckGo(t *testing.T) {
	for _, k := range []string{"BRAVE_API_KEY", "TAVILY_API_KEY", "SEARXNG_URL", "SLEIPNIR_WEB_SEARCH"} {
		t.Setenv(k, "")
	}
	if b, ok := BackendFromEnv().(*DuckDuckGo); !ok || b.Name() != "duckduckgo" {
		t.Fatalf("backend %T", BackendFromEnv())
	}
	t.Setenv("SLEIPNIR_WEB_SEARCH", "off")
	if b := BackendFromEnv(); b != nil {
		t.Fatalf("off still searches with %T", b)
	}
}
