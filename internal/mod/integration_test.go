package mod_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/mod"
	"github.com/cinderflaer/cobalt/internal/types"
)

type itNet struct {
	types.NetClient
	on    bool
	calls []bool
}

func (f *itNet) SetPoisoningEnabled(e bool) { f.on = e; f.calls = append(f.calls, e) }
func (f *itNet) IsPoisoningEnabled() bool   { return f.on }

func itMgr(t testing.TB, dirs ...string) *mod.Manager {
	t.Helper()
	cfg := config.ModsConfig{Enabled: true, Dirs: dirs}
	m, err := mod.NewManager(cfg, mod.WithStatePath(filepath.Join(t.TempDir(), "state.json")))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func itInfo(t testing.TB, m *mod.Manager, id string) types.ModInfo {
	t.Helper()
	for _, mi := range m.ListMods() {
		if mi.ID == id {
			return mi
		}
	}
	t.Fatalf("mod %s not found", id)
	return types.ModInfo{}
}

func itReq(url, page, typ string) *types.ModHookContext {
	c := &types.ModHookContext{URL: url, Method: "GET", Headers: http.Header{}, Metadata: map[string]string{}}
	if page != "" {
		c.Headers.Set("Referer", page)
	}
	if typ != "" {
		c.Metadata["resource_type"] = typ
	}
	return c
}

func itHas(css []string, s string) bool { return strings.Contains(strings.Join(css, "\n"), s) }

func TestBuiltinInventory(t *testing.T) {
	m := itMgr(t)
	all := m.ListMods()
	if len(all) != 5 {
		t.Fatalf("expected 5 built-in mods (clean-links, cobalt-reader, data-poisoning, ublock-origin, youtube-native), got %d: %+v", len(all), all)
	}
	for _, mi := range all {
		if mi.LastError != "" {
			t.Errorf("%s LastError=%q", mi.ID, mi.LastError)
		}
	}
	cl := itInfo(t, m, "clean-links")
	if !cl.Enabled || m.IsCore("clean-links") || !cl.HasJS {
		t.Errorf("cl %+v", cl)
	}
	yt := itInfo(t, m, "youtube-native")
	if yt.Enabled || m.IsCore("youtube-native") || !yt.HasJS {
		t.Errorf("yt %+v", yt)
	}
	dp := itInfo(t, m, "data-poisoning")
	if !dp.Enabled || !m.IsCore("data-poisoning") {
		t.Fatalf("dp %+v", dp)
	}
	core := false
	for _, h := range dp.Hooks {
		core = core || h == "core"
	}
	if !core {
		t.Errorf("no core hook: %v", dp.Hooks)
	}
	if err := m.SetEnabled("data-poisoning", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
	ub := itInfo(t, m, "ublock-origin")
	if !ub.Enabled || m.IsCore("ublock-origin") || !ub.HasJS || !ub.HasCSS {
		t.Errorf("ub %+v", ub)
	}
	rd := itInfo(t, m, "cobalt-reader")
	if rd.Enabled || m.IsCore("cobalt-reader") || !rd.HasJS || !rd.HasCSS {
		t.Errorf("rd %+v", rd)
	}
}

func TestUBlockEndToEnd(t *testing.T) {
	m := itMgr(t)
	for _, u := range []string{"https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js", "https://ad.doubleclick.net/pixel"} {
		c := itReq(u, "https://news.ycombinator.com/", "script")
		_ = m.RunRequestHooks(c)
		if !c.Cancel || c.Metadata["ublock_blocked"] != "true" || c.Metadata["blocked_by"] != "ublock-origin" {
			t.Errorf("%s not blocked: %+v", u, c.Metadata)
		}
	}
	c := itReq("https://doubleclick.net/instream/ad_status.js", "https://example.com/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("instream exception ignored")
	}
	c = itReq("https://www.google-analytics.com/analytics.js", "https://example.com/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("domain exception ignored")
	}
	c = itReq("https://www.google-analytics.com/analytics.js", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if !c.Cancel {
		t.Error("other.org should block")
	}
	// page_url metadata path
	c = itReq("https://www.google-analytics.com/analytics.js", "", "script")
	c.Metadata["page_url"] = "https://example.com/"
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("page_url exception ignored")
	}

	css := m.CollectInjectedCSS("https://news.ycombinator.com/")
	if !itHas(css, ".ad-banner") || !itHas(css, "#onetrust-banner-sdk") {
		t.Errorf("generic css missing: %v", css)
	}
	css = m.CollectInjectedCSS("https://example.com/article")
	if !itHas(css, ".sponsored-box") {
		t.Errorf("sponsored-box missing: %v", css)
	}
	if itHas(css, ".ad-banner") {
		t.Errorf(".ad-banner not excepted: %v", css)
	}

	if err := m.SetEnabled("ublock-origin", false); err != nil {
		t.Fatal(err)
	}
	c = itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if c.Cancel {
		t.Error("blocking after disable")
	}
	if itHas(m.CollectInjectedCSS("https://news.ycombinator.com/"), ".ad-banner") {
		t.Error("css after disable")
	}
	_ = m.SetEnabled("ublock-origin", true)
	c = itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script")
	_ = m.RunRequestHooks(c)
	if !c.Cancel || !itHas(m.CollectInjectedCSS("https://news.ycombinator.com/"), ".ad-banner") {
		t.Error("re-enable failed")
	}
}

func TestDataPoisoningEndToEnd(t *testing.T) {
	m := itMgr(t)
	// Disable clean-links so data-poisoning's query-param decoy rewriter is exercised directly.
	if err := m.SetEnabled("clean-links", false); err != nil {
		t.Fatal(err)
	}
	u := "https://shop.example.org/item?id=42&utm_source=google&fbclid=real123"
	c := itReq(u, "", "document")
	if err := m.RunRequestHooks(c); err != nil {
		t.Fatal(err)
	}
	t.Logf("url=%s meta=%v hdr=%v", c.URL, c.Metadata, c.Headers)
	if c.Cancel {
		t.Fatal("cancelled")
	}
	if !strings.Contains(c.URL, "id=42") || strings.Contains(c.URL, "google") || strings.Contains(c.URL, "real123") {
		t.Errorf("url not rewritten: %s", c.URL)
	}
	if c.Metadata["poison_actions"] == "" {
		t.Error("no poison_actions")
	}
	if c.Headers.Get("X-Cobalt-Poison") != "active" {
		t.Errorf("BUG: decoy headers not set on param-rewritten request: %v", c.Headers)
	}
	n := itReq("https://shop.example.org/plain", "", "document")
	_ = m.RunRequestHooks(n)
	if n.Headers.Get("X-Cobalt-Poison") != "active" || n.Headers.Get("Sec-GPC") != "1" {
		t.Errorf("headers missing on normal request: %v", n.Headers)
	}

	r := &types.ModHookContext{URL: "https://shop.example.org/", Headers: http.Header{}, Metadata: map[string]string{}}
	r.Headers.Set("Set-Cookie", "_ga=GA1.2.real; Path=/")
	_ = m.RunResponseHooks(r)
	if sc := r.Headers.Get("Set-Cookie"); strings.Contains(sc, "real") || !strings.HasPrefix(sc, "_ga=") {
		t.Errorf("cookie not poisoned: %q", sc)
	}
}

func TestCleanLinksRelaysAndTracking(t *testing.T) {
	m := itMgr(t)

	cases := []struct {
		name      string
		in        string
		want      string
		unwrapped bool
	}{
		{
			name:      "google /url q",
			in:        "https://www.google.com/url?q=https%3A%2F%2Fexample.org%2Ffile.tar.gz%3Futm_source%3Dgoogle&sa=U&ved=2ahU",
			want:      "https://example.org/file.tar.gz",
			unwrapped: true,
		},
		{
			name:      "google co.uk /url url",
			in:        "https://www.google.co.uk/url?url=https%3A%2F%2Fdocs.example.org%2Fguide%3Fpage%3D2",
			want:      "https://docs.example.org/guide?page=2",
			unwrapped: true,
		},
		{
			name:      "google amp",
			in:        "https://www.google.com/amp/s/news.example.org/story/42?utm_medium=amp#top",
			want:      "https://news.example.org/story/42#top",
			unwrapped: true,
		},
		{
			name:      "ampproject cdn",
			in:        "https://news-example-org.cdn.ampproject.org/c/s/news.example.org/post?fbclid=xyz",
			want:      "https://news.example.org/post",
			unwrapped: true,
		},
		{
			name:      "facebook l.php",
			in:        "https://l.facebook.com/l.php?u=https%3A%2F%2Fexample.org%2Farticle%3Fid%3D9%26fbclid%3DIwAR1&h=AT0xyz",
			want:      "https://example.org/article?id=9",
			unwrapped: true,
		},
		{
			name:      "facebook mobile lm.facebook.com",
			in:        "https://lm.facebook.com/l.php?u=https%3A%2F%2Fexample.org%2Fm",
			want:      "https://example.org/m",
			unwrapped: true,
		},
		{
			name:      "instagram l.instagram.com",
			in:        "https://l.instagram.com/?u=https%3A%2F%2Fexample.org%2Fbio%3Figshid%3Dabc&e=AT1",
			want:      "https://example.org/bio",
			unwrapped: true,
		},
		{
			name:      "messenger l.messenger.com",
			in:        "https://l.messenger.com/l.php?u=https%3A%2F%2Fexample.org%2Fchat",
			want:      "https://example.org/chat",
			unwrapped: true,
		},
		{
			name:      "youtube redirect",
			in:        "https://www.youtube.com/redirect?event=video_description&q=https%3A%2F%2Fgithub.com%2Fgolang%2Fgo%3Futm_source%3Dyt&redir_token=QUFF",
			want:      "https://github.com/golang/go",
			unwrapped: true,
		},
		{
			name:      "reddit out.reddit.com",
			in:        "https://out.reddit.com/t3_abc?url=https%3A%2F%2Fexample.org%2Fthread&token=tok",
			want:      "https://example.org/thread",
			unwrapped: true,
		},
		{
			name:      "steam linkfilter u",
			in:        "https://steamcommunity.com/linkfilter/?u=https%3A%2F%2Fmods.example.org%2Fpack.zip",
			want:      "https://mods.example.org/pack.zip",
			unwrapped: true,
		},
		{
			name:      "steam linkfilter url",
			in:        "https://steamcommunity.com/linkfilter/?url=https%3A%2F%2Fmods.example.org%2Fpack2.zip",
			want:      "https://mods.example.org/pack2.zip",
			unwrapped: true,
		},
		{
			name:      "outlook safelinks",
			in:        "https://nam10.safelinks.protection.outlook.com/?url=https%3A%2F%2Ffiles.example.org%2Freport.pdf%3Fmc_cid%3D123&data=05&sdata=abc&reserved=0",
			want:      "https://files.example.org/report.pdf",
			unwrapped: true,
		},
		{
			name:      "slack redir",
			in:        "https://slack-redir.net/link?url=https%3A%2F%2Fdocs.example.org%2Frfc",
			want:      "https://docs.example.org/rfc",
			unwrapped: true,
		},
		{
			name:      "duckduckgo /l/",
			in:        "https://duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F&rut=123",
			want:      "https://go.dev/doc/",
			unwrapped: true,
		},
		{
			name:      "bing /ck/a a1 base64url",
			in:        "https://www.bing.com/ck/a?!&&p=123&u=a1aHR0cHM6Ly9leGFtcGxlLm9yZy9wYWdlP2lkPTQmdXRtX3NvdXJjZT1iaW5n&ntb=1",
			want:      "https://example.org/page?id=4",
			unwrapped: true,
		},
		{
			name:      "yahoo r.search.yahoo.com",
			in:        "https://r.search.yahoo.com/_ylt=Awr9/RV=2/RE=1700/RO=10/RU=https%3a%2f%2fexample.org%2fresult%3fgclid%3d99/RK=2/RS=abc-",
			want:      "https://example.org/result",
			unwrapped: true,
		},
		{
			name:      "proofpoint v2",
			in:        "https://urldefense.proofpoint.com/v2/url?u=https-3A__my-2Dsite.example.org_files_release.pdf-3Fid-3D9&d=DwMFAg",
			want:      "https://my-site.example.org/files/release.pdf?id=9",
			unwrapped: true,
		},
		{
			name:      "proofpoint v3",
			in:        "https://urldefense.com/v3/__https://example.org/files/spec.pdf?id=7&utm_campaign=mail__;!!AbCdEf$",
			want:      "https://example.org/files/spec.pdf?id=7",
			unwrapped: true,
		},
		{
			name:      "linksynergy",
			in:        "https://click.linksynergy.com/deeplink?id=1&mid=2&murl=https%3A%2F%2Fshop.example.org%2Fitem",
			want:      "https://shop.example.org/item",
			unwrapped: true,
		},
		{
			name:      "skimresources",
			in:        "https://go.skimresources.com/?id=1&url=https%3A%2F%2Fshop.example.org%2Fdeal",
			want:      "https://shop.example.org/deal",
			unwrapped: true,
		},
		{
			name:      "redirectingat",
			in:        "https://go.redirectingat.com/?id=1&url=https%3A%2F%2Fshop.example.org%2Fdeal2",
			want:      "https://shop.example.org/deal2",
			unwrapped: true,
		},
		{
			name:      "tumblr redirect",
			in:        "https://t.umblr.com/redirect?z=https%3A%2F%2Fblog.example.org%2Fpost&t=abc",
			want:      "https://blog.example.org/post",
			unwrapped: true,
		},
		{
			name:      "vk away",
			in:        "https://vk.com/away.php?to=https%3A%2F%2Fexample.org%2Fnews&post=1",
			want:      "https://example.org/news",
			unwrapped: true,
		},
		{
			name:      "gate.sc",
			in:        "https://gate.sc/?url=https%3A%2F%2Fmusic.example.org%2Ftrack",
			want:      "https://music.example.org/track",
			unwrapped: true,
		},
		{
			name:      "exit.sc",
			in:        "https://exit.sc/?url=https%3A%2F%2Fmusic.example.org%2Falbum",
			want:      "https://music.example.org/album",
			unwrapped: true,
		},
		{
			name:      "href.li",
			in:        "https://href.li/?https://files.example.org/archive.zip",
			want:      "https://files.example.org/archive.zip",
			unwrapped: true,
		},
		{
			name:      "zhihu",
			in:        "https://link.zhihu.com/?target=https%3A%2F%2Fpaper.example.org%2Fpdf",
			want:      "https://paper.example.org/pdf",
			unwrapped: true,
		},
		{
			name:      "deref-gmx",
			in:        "https://deref-gmx.net/mail/client/abc/dereferrer/?redirectUrl=https%3A%2F%2Fexample.org%2Fdoc",
			want:      "https://example.org/doc",
			unwrapped: true,
		},
		{
			name:      "deref-web.de",
			in:        "https://deref-web.de/mail/client/abc/dereferrer/?redirectUrl=https%3A%2F%2Fexample.org%2Fdoc2",
			want:      "https://example.org/doc2",
			unwrapped: true,
		},
		{
			name:      "awstrack.me",
			in:        "https://abc.r.us-east-1.awstrack.me/L0/https:%2F%2Fexample.org%2Fdl%3Fid%3D3%26utm_source%3Dses/1/0100018a",
			want:      "https://example.org/dl?id=3",
			unwrapped: true,
		},
		{
			name:      "generic file download relay",
			in:        "https://relay.example.net/download?url=https%3A%2F%2Fcdn.example.org%2Fdistro.iso",
			want:      "https://cdn.example.org/distro.iso",
			unwrapped: true,
		},
		{
			name:      "generic /dl/ relay",
			in:        "https://mirror-hop.example.net/dl/start?target=https%3A%2F%2Fcdn.example.org%2Fapp.tar.gz",
			want:      "https://cdn.example.org/app.tar.gz",
			unwrapped: true,
		},
		{
			name:      "chained 3-hop relay + tracking + fragment",
			in:        "https://www.google.com/url?q=" + "https%3A%2F%2Fnam01.safelinks.protection.outlook.com%2F%3Furl%3Dhttps%253A%252F%252Fl.facebook.com%252Fl.php%253Fu%253Dhttps%25253A%25252F%25252Fcdn.example.org%25252Ffile.zip%25253Fid%25253D5%252526utm_source%25253Dnl%252526fbclid%25253Dxyz%252523sha256",
			want:      "https://cdn.example.org/file.zip?id=5#sha256",
			unwrapped: true,
		},
		{
			name:      "tracking params stripped, functional preserved",
			in:        "https://example.org/search?q=cobalt&page=2&sort=date&lang=en&utm_source=tw&utm_medium=social&fbclid=1&gclid=2&gbraid=3&wbraid=4&msclkid=5&si=6&srsltid=7&pk_campaign=8&mtm_source=9&hsa_cam=10&_hsenc=11&mkt_tok=12#results",
			want:      "https://example.org/search?q=cobalt&page=2&sort=date&lang=en#results",
			unwrapped: false,
		},
		{
			name:      "youtube watch keeps v and t, strips si",
			in:        "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s&si=tracktoken",
			want:      "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s",
			unwrapped: false,
		},
		{
			name:      "amazon junk params and /ref= stripped",
			in:        "https://www.amazon.com/dp/B08N5WRWNW/ref=sr_1_1?tag=aff-20&linkCode=ll1&psc=1&pd_rd_w=abc&pf_rd_p=def&qid=1700&sr=8-1&sprefix=book&crid=XYZ&dib=1&dib_tag=se&ascsubtag=sub",
			want:      "https://www.amazon.com/dp/B08N5WRWNW",
			unwrapped: false,
		},
		{
			name:      "non-amazon tag param preserved",
			in:        "https://blog.example.org/posts?tag=golang&page=3&utm_campaign=launch",
			want:      "https://blog.example.org/posts?tag=golang&page=3",
			unwrapped: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := itReq(tc.in, "", "document")
			if err := m.RunRequestHooks(c); err != nil {
				t.Fatal(err)
			}
			if c.Cancel {
				t.Fatalf("unexpected cancel for %s", tc.in)
			}
			if c.URL != tc.want {
				t.Errorf("URL = %q, want %q", c.URL, tc.want)
			}
			if c.Metadata["clean_links_original"] != tc.in {
				t.Errorf("clean_links_original = %q, want %q", c.Metadata["clean_links_original"], tc.in)
			}
			if tc.unwrapped && c.Metadata["clean_links_unwrapped"] != "true" {
				t.Errorf("expected clean_links_unwrapped=true, got %+v", c.Metadata)
			}
			if !tc.unwrapped && c.Metadata["clean_links_unwrapped"] == "true" {
				t.Errorf("unexpected clean_links_unwrapped=true on param-only clean: %+v", c.Metadata)
			}
		})
	}
}

func TestCleanLinksSecurityAndAuthGuards(t *testing.T) {
	m := itMgr(t)

	mustNotChange := []struct {
		name string
		url  string
	}{
		{"javascript scheme", "https://www.google.com/url?q=javascript%3Aalert(1)"},
		{"cobalt scheme", "https://www.google.com/url?q=cobalt%3A%2F%2Fmods"},
		{"file scheme", "https://www.google.com/url?q=file%3A%2F%2F%2Fetc%2Fpasswd"},
		{"data scheme", "https://www.google.com/url?q=data%3Atext%2Fhtml%2C%3Cscript%3Ealert(1)%3C%2Fscript%3E"},
		{"scheme relative", "https://www.google.com/url?q=%2F%2Fevil.example%2Fphish"},
		{"empty host", "https://www.google.com/url?q=https%3A%2F%2F"},
		{"crlf injection", "https://www.google.com/url?q=https%3A%2F%2Fexample.org%0d%0aX-Injected%3A1"},
		{"oauth google", "https://accounts.google.com/o/oauth2/v2/auth?client_id=abc&redirect_uri=https%3A%2F%2Fapp.example.org%2Fcb&response_type=code"},
		{"oauth github", "https://github.com/login/oauth/authorize?client_id=123&redirect_uri=https%3A%2F%2Fapp.example.org%2Fcb"},
		{"auth redirect path", "https://example.org/auth/redirect?redirect_uri=https%3A%2F%2Fapp.example.org%2Fcb"},
		{"login next", "https://auth.example.org/login?next=https%3A%2F%2Fapp.example.org%2Fhome"},
		{"signin continue", "https://example.org/signin?continue=https%3A%2F%2Fexample.org%2Fdashboard"},
		{"sso saml", "https://sso.corp.example/saml/redirect?url=https%3A%2F%2Fintranet.example"},
		{"logout redirect", "https://example.org/logout?redirect=https%3A%2F%2Fexample.org%2F"},
		{"normal clean url", "https://example.org/docs?q=search&p=1#intro"},
	}

	for _, tc := range mustNotChange {
		t.Run(tc.name, func(t *testing.T) {
			c := itReq(tc.url, "", "document")
			if err := m.RunRequestHooks(c); err != nil {
				t.Fatal(err)
			}
			if c.URL != tc.url {
				t.Errorf("URL mutated from %q to %q", tc.url, c.URL)
			}
			if c.Metadata["clean_links_unwrapped"] == "true" {
				t.Errorf("unexpected clean_links_unwrapped=true for %q", tc.url)
			}
		})
	}
}

func TestCleanLinksDOMAndToggle(t *testing.T) {
	m := itMgr(t)

	html := `<!doctype html><html><body>
<a class="res" href="https://www.google.com/url?q=https%3A%2F%2Fcdn.example.org%2Ffile.zip%3Futm_source%3Dsearch&amp;sa=U">Download</a>
<a href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdl%2F">Go</a>
<a href='https://out.reddit.com/t3_1?url=https%3A%2F%2Fexample.org%2Fstory%3Fid%3D7%26fbclid%3Dabc'>Reddit</a>
<a href="/article?id=5&utm_medium=nav">Relative</a>
<a href="https://www.google.com/url?q=javascript%3Aalert(1)">Bad</a>
<a href="https://github.com/login/oauth/authorize?client_id=1&redirect_uri=https%3A%2F%2Fapp.test%2Fcb">OAuth</a>
<script>var untouched = '<a href="https://out.reddit.com/?url=https%3A%2F%2Fexample.org%2Fscript">';</script>
</body></html>`

	doc := &types.ModHookContext{URL: "https://search.example.org/", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
	if err := m.RunDOMHooks(doc); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`href="https://cdn.example.org/file.zip"`,
		`href="https://go.dev/dl/"`,
		`href='https://example.org/story?id=7'`,
		`href="/article?id=5"`,
		`href="https://www.google.com/url?q=javascript%3Aalert(1)"`,
		`href="https://github.com/login/oauth/authorize?client_id=1&redirect_uri=https%3A%2F%2Fapp.test%2Fcb"`,
		`var untouched = '<a href="https://out.reddit.com/?url=https%3A%2F%2Fexample.org%2Fscript">';`,
	} {
		if !strings.Contains(doc.HTML, want) {
			t.Errorf("DOM missing %q\ngot HTML:\n%s", want, doc.HTML)
		}
	}
	if doc.Metadata["clean_links_dom_cleaned"] != "4" {
		t.Errorf("clean_links_dom_cleaned = %q, want 4", doc.Metadata["clean_links_dom_cleaned"])
	}

	// Toggle OFF -> no rewriting in onRequest or onDOM.
	if err := m.SetEnabled("clean-links", false); err != nil {
		t.Fatal(err)
	}
	relayURL := "https://l.facebook.com/l.php?u=https%3A%2F%2Fexample.org%2Fdoc"
	c := itReq(relayURL, "", "document")
	_ = m.RunRequestHooks(c)
	if c.URL != relayURL {
		t.Errorf("disabled clean-links still rewrote request: %q", c.URL)
	}
	docOff := &types.ModHookContext{URL: "https://search.example.org/", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
	_ = m.RunDOMHooks(docOff)
	if docOff.HTML != html {
		t.Errorf("disabled clean-links still rewrote DOM")
	}

	// Toggle back ON -> works again.
	if err := m.SetEnabled("clean-links", true); err != nil {
		t.Fatal(err)
	}
	c2 := itReq(relayURL, "", "document")
	_ = m.RunRequestHooks(c2)
	if c2.URL != "https://example.org/doc" {
		t.Errorf("re-enabled clean-links did not unwrap: %q", c2.URL)
	}
	if errStr := itInfo(t, m, "clean-links").LastError; errStr != "" {
		t.Errorf("clean-links recorded unexpected LastError: %q", errStr)
	}
}

func TestCleanLinksLargeDOMAndMalformedInput(t *testing.T) {
	m := itMgr(t)

	// Malformed percent encoding and broken base64 must never throw or error.
	for _, weird := range []string{
		"https://www.google.com/url?q=%ZZ%2",
		"https://www.bing.com/ck/a?u=a1!!!not-base64!!!",
		"https://urldefense.proofpoint.com/v2/url?u=-ZZ_bad",
		"https://example.org/page?%ZZ=1&utm_source=x&id=2",
	} {
		c := itReq(weird, "", "document")
		if err := m.RunRequestHooks(c); err != nil {
			t.Fatalf("RunRequestHooks(%q): %v", weird, err)
		}
	}

	// Large HTML (25 unique relay links + 75 normal links) must scan linearly inside goja's 50ms timeout (even under -race).
	var b strings.Builder
	b.WriteString("<!doctype html><html><body>")
	for i := 0; i < 25; i++ {
		b.WriteString(`<article class="card"><p>Lorem ipsum dolor sit amet, consectetur adipiscing elit. `)
		b.WriteString(`<a href="https://duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fdoc%3Fid%3D` + string(rune('a'+(i%26))) + string(rune('0'+(i%10))) + `%26utm_source%3Dddg">Link</a>`)
		b.WriteString(` <a href="https://example.org/plain">Plain</a> <a href="/about">About</a> <a href="#top">Top</a></p></article>`)
	}
	b.WriteString("</body></html>")

	doc := &types.ModHookContext{URL: "https://duckduckgo.com/html/?q=test", HTML: b.String(), Headers: http.Header{}, Metadata: map[string]string{}}
	if err := m.RunDOMHooks(doc); err != nil {
		t.Fatal(err)
	}
	if errStr := itInfo(t, m, "clean-links").LastError; errStr != "" {
		t.Fatalf("clean-links LastError after large DOM / malformed inputs: %q", errStr)
	}
	if doc.Metadata["clean_links_dom_cleaned"] != "25" {
		t.Errorf("clean_links_dom_cleaned = %q, want 25", doc.Metadata["clean_links_dom_cleaned"])
	}
	if strings.Contains(doc.HTML, "duckduckgo.com/l/") {
		t.Errorf("relay links remained in large DOM")
	}
}

func TestYouTubeNativeRenderer(t *testing.T) {
	m := itMgr(t)
	if err := m.SetEnabled("youtube-native", true); err != nil {
		t.Fatalf("enabling youtube-native failed: %v", err)
	}

	t.Run("search results and XSS escaping", func(t *testing.T) {
		html := `<!doctype html><html><head><title>YouTube</title></head><body><ytd-app></ytd-app><script>var ytInitialData = {
			"contents": {"twoColumnSearchResultsRenderer": {"primaryContents": {"sectionListRenderer": {"contents": [{"itemSectionRenderer": {"contents": [
				{"videoRenderer": {
					"videoId": "dQw4w9WgXcQ",
					"title": {"runs": [{"text": "Learn Go <script>alert(1)</script> & \"Fast\""}]},
					"ownerText": {"runs": [{"text": "Gopher <b>Lab</b>", "navigationEndpoint": {"browseEndpoint": {"canonicalBaseUrl": "/@gopherlab"}}}]},
					"shortViewCountText": {"simpleText": "1.2M views"},
					"publishedTimeText": {"simpleText": "2 months ago"},
					"lengthText": {"simpleText": "12:34"}
				}},
				{"videoRenderer": {
					"videoId": "javascript:1",
					"title": {"simpleText": "Invalid ID Must Skip"}
				}},
				{"reelItemRenderer": {
					"videoId": "abcDEF_1234",
					"headline": {"simpleText": "Go Tip Short"},
					"viewCountText": {"simpleText": "50K views"}
				}}
			]}}]}}}}
		};</script></body></html>`

		doc := &types.ModHookContext{
			URL:      "https://www.youtube.com/results?search_query=golang+%3Cscript%3E",
			HTML:     html,
			Headers:  http.Header{},
			Metadata: map[string]string{},
		}
		if err := m.RunDOMHooks(doc); err != nil {
			t.Fatal(err)
		}
		if doc.Metadata["youtube_native"] != "active" || doc.Metadata["youtube_native_videos"] != "2" {
			t.Fatalf("unexpected metadata: %+v", doc.Metadata)
		}
		if strings.Contains(doc.HTML, "<script>alert(1)</script>") || strings.Contains(doc.HTML, "<b>Lab</b>") {
			t.Fatalf("unescaped XSS in rendered HTML:\n%s", doc.HTML)
		}
		if strings.Contains(doc.HTML, "Invalid ID Must Skip") {
			t.Fatalf("invalid videoId should have been skipped:\n%s", doc.HTML)
		}
		for _, want := range []string{
			`action="https://www.youtube.com/results"`,
			`name="search_query"`,
			`https://www.youtube.com/watch?v=dQw4w9WgXcQ`,
			`https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg`,
			`Learn Go &lt;script&gt;alert(1)&lt;/script&gt; &amp; &quot;Fast&quot;`,
			`https://www.youtube.com/@gopherlab`,
			`1.2M views`,
			`2 months ago`,
			`12:34`,
			`https://www.youtube.com/watch?v=abcDEF_1234`,
			`Go Tip Short`,
		} {
			if !strings.Contains(doc.HTML, want) {
				t.Errorf("search HTML missing %q\ngot:\n%s", want, doc.HTML)
			}
		}
	})

	t.Run("home feed with richItemRenderer", func(t *testing.T) {
		html := `<html><body><ytd-app></ytd-app><script>window["ytInitialData"] = {
			"contents": {"twoColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {"richGridRenderer": {"contents": [
				{"richItemRenderer": {"content": {"videoRenderer": {
					"videoId": "A1B2C3D4E5F",
					"title": {"simpleText": "Home Video One"},
					"longBylineText": {"simpleText": "Creator One"},
					"shortViewCountText": {"simpleText": "42K views"},
					"publishedTimeText": {"simpleText": "1 day ago"},
					"lengthText": {"simpleText": "8:05"}
				}}}},
				{"gridVideoRenderer": {
					"videoId": "Z9Y8X7W6V5U",
					"title": {"simpleText": "Grid Video Two"},
					"shortBylineText": {"simpleText": "Creator Two"}
				}}
			]}}}}]}}
		};</script></body></html>`

		doc := &types.ModHookContext{URL: "https://www.youtube.com/", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
		if err := m.RunDOMHooks(doc); err != nil {
			t.Fatal(err)
		}
		if doc.Metadata["youtube_native"] != "active" || doc.Metadata["youtube_native_videos"] != "2" {
			t.Fatalf("home metadata = %+v", doc.Metadata)
		}
		if !strings.Contains(doc.HTML, "Home Video One") || !strings.Contains(doc.HTML, "Grid Video Two") {
			t.Errorf("home videos missing:\n%s", doc.HTML)
		}
	})

	t.Run("watch page with player response and related videos", func(t *testing.T) {
		html := `<html><body><ytd-app></ytd-app>
		<script>var ytInitialPlayerResponse = {"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Watch Title <img src=x onerror=1>","author":"Rick","viewCount":"1500000","lengthSeconds":"213","shortDescription":"Official music video description."}};var meta = document.createElement('meta');</script>
		<script>var ytInitialData = {"contents":{"twoColumnWatchNextResults":{"results":{"results":{"contents":[
			{"videoPrimaryInfoRenderer":{"dateText":{"simpleText":"Oct 25, 2009"}}}
		]}},"secondaryResults":{"secondaryResults":{"results":[
			{"compactVideoRenderer":{"videoId":"REL_1234567","title":{"simpleText":"Related Compact Video"},"shortBylineText":{"simpleText":"Channel R"},"lengthText":{"simpleText":"4:20"}}},
			{"lockupViewModel":{"contentId":"LCK_7654321","metadata":{"lockupMetadataViewModel":{"title":{"content":"Related Lockup Video"},"metadata":{"contentMetadataViewModel":{"metadataRows":[{"metadataParts":[{"text":{"content":"Lockup Channel"}}]},{"metadataParts":[{"text":{"content":"99K views"}},{"text":{"content":"3 days ago"}}]}]}}}}}}
		]}}}}};</script></body></html>`

		doc := &types.ModHookContext{URL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
		if err := m.RunDOMHooks(doc); err != nil {
			t.Fatal(err)
		}
		if doc.Metadata["youtube_native"] != "active" || doc.Metadata["youtube_native_mode"] != "watch" || doc.Metadata["youtube_native_videos"] != "2" {
			t.Fatalf("watch metadata = %+v", doc.Metadata)
		}
		if strings.Contains(doc.HTML, "<img src=x onerror=1>") {
			t.Fatalf("unescaped title in watch HTML:\n%s", doc.HTML)
		}
		for _, want := range []string{
			`Watch Title &lt;img src=x onerror=1&gt;`,
			`https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg`,
			`1,500,000 views`,
			`Oct 25, 2009`,
			`3:33`,
			`Official music video description.`,
			`Related Compact Video`,
			`https://www.youtube.com/watch?v=REL_1234567`,
			`Related Lockup Video`,
			`https://www.youtube.com/watch?v=LCK_7654321`,
		} {
			if !strings.Contains(doc.HTML, want) {
				t.Errorf("watch HTML missing %q\ngot:\n%s", want, doc.HTML)
			}
		}
	})

	t.Run("empty consent feed renders helpful search page", func(t *testing.T) {
		html := `<html><body><ytd-app></ytd-app><script>var ytInitialData = {"responseContext":{}};</script></body></html>`
		doc := &types.ModHookContext{URL: "https://www.youtube.com/", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
		if err := m.RunDOMHooks(doc); err != nil {
			t.Fatal(err)
		}
		if doc.Metadata["youtube_native"] != "active" || doc.Metadata["youtube_native_videos"] != "0" {
			t.Fatalf("empty feed metadata = %+v", doc.Metadata)
		}
		if !strings.Contains(doc.HTML, `action="https://www.youtube.com/results"`) {
			t.Errorf("expected working search form on empty feed:\n%s", doc.HTML)
		}
	})

	t.Run("malformed JSON and absent ytInitialData stay untouched", func(t *testing.T) {
		for _, raw := range []string{
			`<html><body><script>var ytInitialData = {broken json;</script></body></html>`,
			`<html><body><h1>Plain page without ytInitialData</h1></body></html>`,
		} {
			doc := &types.ModHookContext{URL: "https://www.youtube.com/", HTML: raw, Headers: http.Header{}, Metadata: map[string]string{}}
			if err := m.RunDOMHooks(doc); err != nil {
				t.Fatal(err)
			}
			if doc.HTML != raw {
				t.Errorf("HTML was unexpectedly mutated:\ngot:  %q\nwant: %q", doc.HTML, raw)
			}
			if doc.Metadata["youtube_native"] != "" {
				t.Errorf("unexpected youtube_native metadata on fallback: %+v", doc.Metadata)
			}
		}
		if errStr := itInfo(t, m, "youtube-native").LastError; errStr != "" {
			t.Errorf("youtube-native recorded unexpected LastError: %q", errStr)
		}
	})
}

func TestRegisterCoreDataPoisoningKeepsBuiltin(t *testing.T) {
	m := itMgr(t)
	fn := &itNet{}
	if err := m.RegisterCoreDataPoisoningMod(fn); err != nil {
		t.Fatal(err)
	}
	if !fn.on {
		t.Error("poisoning not synced on")
	}
	if !itInfo(t, m, "data-poisoning").HasJS {
		t.Error("builtin JS replaced")
	}
	c := itReq("https://shop.example.org/x", "", "")
	_ = m.RunRequestHooks(c)
	if c.Headers.Get("X-Cobalt-Poison") != "active" {
		t.Error("JS mod inactive")
	}
	if err := m.SetEnabled("data-poisoning", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
	if !fn.on {
		t.Error("poisoning turned off")
	}
}

func TestCobaltReaderEndToEnd(t *testing.T) {
	m := itMgr(t)
	html := "<aside>sidebar</aside><article>hello</article>"
	dom := func() *types.ModHookContext {
		return &types.ModHookContext{URL: "https://example.com/post", HTML: html, Headers: http.Header{}, Metadata: map[string]string{}}
	}
	if itHas(m.CollectInjectedCSS("https://example.com/post"), "68ch") {
		t.Error("reader CSS while disabled")
	}
	c := dom()
	_ = m.RunDOMHooks(c)
	if !strings.Contains(c.HTML, "<aside>") || c.Metadata["reader_mode"] != "" {
		t.Errorf("disabled reader touched DOM: %q", c.HTML)
	}
	if err := m.SetEnabled("cobalt-reader", true); err != nil {
		t.Fatal(err)
	}
	if !itHas(m.CollectInjectedCSS("https://example.com/post"), "68ch") {
		t.Error("reader CSS missing")
	}
	c = dom()
	_ = m.RunDOMHooks(c)
	if strings.Contains(c.HTML, "aside") || !strings.Contains(c.HTML, "<article>hello</article>") || c.Metadata["reader_mode"] != "active" {
		t.Errorf("reader DOM wrong: %q %v", c.HTML, c.Metadata)
	}
}

func TestDiskOverrideHotReload(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "ublock-origin")
	if err := os.MkdirAll(md, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("../../mods/ublock-origin/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(md, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", manifest)
	write("filters.txt", []byte("||custom-tracker.test^\n"))
	m := itMgr(t, dir)
	blocked := func(u string) bool {
		c := itReq(u, "https://other.org/", "script")
		_ = m.RunRequestHooks(c)
		return c.Cancel
	}
	if !blocked("https://custom-tracker.test/t.js") {
		t.Fatalf("override not applied: %+v", itInfo(t, m, "ublock-origin"))
	}
	if blocked("https://ad.doubleclick.net/pixel") {
		t.Error("builtin list leaked into override")
	}
	write("filters.txt", []byte("||other-tracker.test^\n"))
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	if blocked("https://custom-tracker.test/t.js") || !blocked("https://other-tracker.test/t.js") {
		t.Error("hot reload of filters.txt not applied")
	}
}

func TestMicrokernelFrame(t *testing.T) {
	m := itMgr(t)
	err := m.RegisterCoreModule(mod.NativeMod{
		ID: "it-core", Name: "IT Core", Version: "1",
		OnDisplayList: func(dl *types.DisplayList, _ string) error { dl.ContentHeight = 777; return nil },
		OnUIPage: func(route string) (string, bool) {
			if route == "cobalt://custom" {
				return "<h1>custom</h1>", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dl := &types.DisplayList{}
	if err := m.RunDisplayListHooks(dl, "https://example.com/"); err != nil || dl.ContentHeight != 777 {
		t.Errorf("dl=%+v err=%v", dl, err)
	}
	if h, ok := m.ResolveModPage("cobalt://custom"); !ok || !strings.Contains(h, "custom") {
		t.Errorf("page %q %v", h, ok)
	}
	if _, ok := m.ResolveModPage("cobalt://nope"); ok {
		t.Error("unhandled route resolved")
	}
	if err := m.SetEnabled("it-core", false); !errors.Is(err, mod.ErrCoreModLocked) {
		t.Errorf("err=%v", err)
	}
}

func BenchmarkRequestHooks(b *testing.B) {
	m := itMgr(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.RunRequestHooks(itReq("https://ad.doubleclick.net/pixel", "https://other.org/", "script"))
	}
}

func BenchmarkCollectInjectedCSS(b *testing.B) {
	m := itMgr(b)
	for i := 0; i < b.N; i++ {
		m.CollectInjectedCSS("https://example.com/article")
	}
}
