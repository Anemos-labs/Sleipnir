package web

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// DuckDuckGo searches the web through DuckDuckGo's HTML endpoint, which needs no key: the backend web_search uses when no keyed
// one (Brave, Tavily, SearXNG) is configured, so that agents can look for an existing, maintained solution before they build one.
// Its page is parsed, not a documented API: a change of its markup shows up as "no results", never as a crash.
type DuckDuckGo struct {
	// Endpoint is the search page (default the public HTML endpoint); tests point it at a local server.
	Endpoint string
	Client   *http.Client
}

// NewDuckDuckGo makes the keyless backend.
func NewDuckDuckGo() *DuckDuckGo { return &DuckDuckGo{} }

// Name returns the backend's configuration identifier.
func (d *DuckDuckGo) Name() string { return "duckduckgo" }

// ddgEndpoint is DuckDuckGo's HTML search page.
const ddgEndpoint = "https://html.duckduckgo.com/html/"

var (
	ddgLink    = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippet = regexp.MustCompile(`(?s)<a[^>]*class="result__snippet"[^>]*>(.*?)</a>`)
	ddgTags    = regexp.MustCompile(`<[^>]+>`)
)

// Search implements Backend.
func (d *DuckDuckGo) Search(ctx context.Context, query string, max int) ([]SearchResult, error) {
	endpoint := d.Endpoint
	if endpoint == "" {
		endpoint = ddgEndpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html")
	resp, err := apiClient(d.Client).Do(req)
	if err != nil {
		return nil, fmt.Errorf("duckduckgo search: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody))
	if err != nil {
		return nil, fmt.Errorf("duckduckgo search: %v", err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, &apiError{Backend: "duckduckgo", Status: resp.StatusCode}
	}
	return parseDuckDuckGo(string(body), max), nil
}

// parseDuckDuckGo reads the results of DuckDuckGo's HTML page: each result's title and link, and the snippet that follows it.
func parseDuckDuckGo(page string, max int) []SearchResult {
	links := ddgLink.FindAllStringSubmatchIndex(page, -1)
	var out []SearchResult
	for i, m := range links {
		if max > 0 && len(out) >= max {
			break
		}
		href := page[m[2]:m[3]]
		title := cleanHTML(page[m[4]:m[5]])
		target := ddgTarget(href)
		if target == "" || title == "" {
			continue
		}
		end := len(page)
		if i+1 < len(links) {
			end = links[i+1][0]
		}
		snippet := ""
		if s := ddgSnippet.FindStringSubmatch(page[m[1]:end]); s != nil {
			snippet = cleanHTML(s[1])
		}
		out = append(out, SearchResult{Title: title, URL: target, Snippet: snippet})
	}
	return out
}

// ddgTarget is the address a result link leads to: DuckDuckGo wraps it in a redirect (/l/?uddg=...); ads, which go through its own
// ad click endpoint, are dropped.
func ddgTarget(href string) string {
	href = html.UnescapeString(href)
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if strings.HasSuffix(u.Host, "duckduckgo.com") {
		if t := u.Query().Get("uddg"); t != "" {
			if tu, err := url.Parse(t); err == nil && (tu.Scheme == "https" || tu.Scheme == "http") {
				return t
			}
		}
		return ""
	}
	if u.Scheme == "https" || u.Scheme == "http" {
		return u.String()
	}
	return ""
}

// cleanHTML turns a fragment of markup into one line of text.
func cleanHTML(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(ddgTags.ReplaceAllString(s, ""))), " ")
}
