package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// browserSitePage is the page of the browser fixture's project: a small shop whose cart has a button that covers the total on
// a narrow screen, something to look at and to point at.
const browserSitePage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Fjord Supply · Cart</title>
<style>
:root{--ink:#1d2433;--muted:#5b6476;--line:#e3e6ee;--accent:#2f6fec}
*{box-sizing:border-box}body{margin:0;font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif;color:var(--ink);background:#f6f7fb}
header{display:flex;align-items:center;justify-content:space-between;padding:16px 28px;background:#fff;border-bottom:1px solid var(--line)}
header b{font-size:20px;letter-spacing:.2px}nav a{margin-left:18px;color:var(--muted);text-decoration:none}
main{max-width:880px;margin:32px auto;padding:0 20px}h1{font-size:28px;margin:0 0 18px}
.item{display:flex;align-items:center;gap:16px;background:#fff;border:1px solid var(--line);border-radius:12px;padding:14px 18px;margin-bottom:10px}
.thumb{width:56px;height:56px;border-radius:10px;background:linear-gradient(135deg,#9db8ff,#2f6fec)}.thumb.b{background:linear-gradient(135deg,#ffd29d,#ec7f2f)}
.item .name{flex:1;font-weight:600}.item .price{font-variant-numeric:tabular-nums}
.summary{position:relative;display:flex;align-items:center;justify-content:space-between;background:#fff;border:1px solid var(--line);border-radius:12px;padding:18px;margin-top:18px}
.total{font-size:22px;font-weight:700}
.pay{background:var(--accent);color:#fff;border:0;border-radius:10px;padding:12px 26px;font-size:16px;font-weight:600}
@media (max-width:600px){.pay{position:absolute;left:12px;top:10px;width:70%}}
</style></head>
<body><header><b>Fjord Supply</b><nav><a href="/">Shop</a><a href="/">Orders</a><a href="/">Account</a></nav></header>
<main><h1>Your cart</h1>
<div class="item"><span class="thumb"></span><span class="name">Wool beanie</span><span class="price">€24.00</span></div>
<div class="item"><span class="thumb b"></span><span class="name">Thermal flask</span><span class="price">€31.50</span></div>
<div class="summary"><span class="total" id="total">Total €55.50</span><button class="pay" id="pay">Pay now</button></div>
</main><script>console.warn('analytics is not configured')</script></body></html>
`

// browser makes the scenario of the session's browser: the main agent opens the project's dev server, looks at it at desktop
// and phone sizes, reads it and reports; a pointing the person sends is answered with what it names.
func (fx *webFixture) browser() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "shop-site")
	if err := writeProject(project, map[string]string{"site/index.html": browserSitePage, "README.md": "# Fjord Supply\n\nThe shop's site: `site/`.\n"}, true); err != nil {
		return fixtureScenario{}, err
	}
	site := httptest.NewServer(http.FileServer(http.Dir(filepath.Join(project, "site"))))
	fx.servers = append(fx.servers, site)
	page := site.URL + "/"
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		if isCompactor(c) {
			return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
		}
		if strings.Contains(c.System, "You describe one image") { // the side request that describes a screenshot for later turns
			return mock.Reply{Text: "A screenshot of a web page: the Fjord Supply cart, two items (Wool beanie €24.00, Thermal flask €31.50) and a summary row with Total €55.50 and a blue Pay now button."}
		}
		tools := false
		for _, m := range c.Messages {
			tools = tools || m.Role == "tool"
		}
		if u := c.LastUser(); strings.Contains(u, "I am pointing at the page") {
			return mock.Reply{Text: "I see the spot you marked: the Pay now button there sits on top of the total on a narrow screen. I will move it below the total for widths under 600 pixels and look again at phone size."}
		} else if !tools && !strings.Contains(u, "shop page") {
			return mock.Reply{Text: "Tell me which page to look at."}
		}
		switch st.next("main") {
		case 0:
			return mock.Reply{Text: "Opening the dev server in the browser.", ToolCalls: []mock.ToolCall{fixtureCall("o1", "browser", map[string]any{"action": "open", "url": page})}}
		case 1:
			return mock.Reply{Text: "The cart loaded. Looking at it at desktop size.", ToolCalls: []mock.ToolCall{fixtureCall("s1", "browser", map[string]any{"action": "screenshot"})}}
		case 2:
			return mock.Reply{Text: "Now at phone size, where layouts usually break.", ToolCalls: []mock.ToolCall{
				fixtureCall("v1", "browser", map[string]any{"action": "viewport", "size": "phone"}),
				fixtureCall("s2", "browser", map[string]any{"action": "screenshot"})}}
		case 3:
			return mock.Reply{Text: "Back to desktop, and the page's elements.", ToolCalls: []mock.ToolCall{
				fixtureCall("v2", "browser", map[string]any{"action": "viewport", "size": "desktop"}),
				fixtureCall("r1", "browser", map[string]any{"action": "read"}),
				fixtureCall("c1", "browser", map[string]any{"action": "console"})}}
		}
		return mock.Reply{Text: "At desktop size the cart reads well. At phone size the Pay now button covers the total (site/index.html, the max-width: 600px rule positions it absolutely). The console has one warning: analytics is not configured. Point at anything else in the Browser tab and I will look at it."}
	}, nil)
	base.Config.Tools.BrowserPath = os.Getenv("SLEIPNIR_TOOLS_BROWSER_PATH")
	base.Config.Tools.Groups.Load = []string{"web"} // the browser tool loads on demand; this scenario drives it
	return fixtureScenario{name: "shop-site", project: project, base: base,
		args:    []string{"--cwd", project, "--mode", "accept-edits"},
		message: "look at the shop page at " + page + " and tell me what looks wrong"}, nil
}
