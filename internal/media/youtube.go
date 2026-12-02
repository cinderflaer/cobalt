package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	maxJSONDepth     = 200
	maxFeedVideos    = 48
	maxRelatedVideos = 24
	minFeedVideos    = 10
	innerTubeBase    = "https://www.youtube.com/youtubei/v1/"
	innerTubeVersion = "2.20241120.01.00"
)

var (
	videoIDRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	channelPathRe = regexp.MustCompile(`^/(?:@[A-Za-z0-9._-]+|channel/[A-Za-z0-9_-]+|c/[A-Za-z0-9._-]+|user/[A-Za-z0-9._-]+)$`)

	dataMarkers = []string{
		"var ytInitialData =", "var ytInitialData=",
		`window["ytInitialData"] =`, `window["ytInitialData"]=`,
		`window['ytInitialData'] =`, `window['ytInitialData']=`,
	}
	playerMarkers = []string{
		"var ytInitialPlayerResponse =", "var ytInitialPlayerResponse=",
		`window["ytInitialPlayerResponse"] =`, `window["ytInitialPlayerResponse"]=`,
		`window['ytInitialPlayerResponse'] =`, `window['ytInitialPlayerResponse']=`,
	}
)

// ytVideo is one extracted, validated video card.
type ytVideo struct {
	ID, Title, Channel, ChannelURL, Views, Published, Duration string
}

// ytDetails holds watch-page metadata.
type ytDetails struct {
	Title, Channel, ChannelURL, Views, Published, Duration, Description string
}

// IsYouTubeURL reports whether rawURL is an http(s) URL on an official YouTube host.
func IsYouTubeURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be":
		return true
	}
	return false
}

// EnhanceYouTubeHTML renders a clean YouTube home/feed/search/watch page from the
// embedded page JSON, falling back to InnerTube through netClient when the HTML
// carries no data (anonymous / EU consent requests). It returns false when the
// URL is not YouTube or nothing renderable was found.
func EnhanceYouTubeHTML(ctx context.Context, rawURL string, htmlBytes []byte, netClient types.NetClient) ([]byte, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !IsYouTubeURL(rawURL) {
		return htmlBytes, false
	}
	if bytes.Contains(htmlBytes, []byte(`data-cobalt-youtube="1"`)) {
		return htmlBytes, false
	}
	u, _ := url.Parse(strings.TrimSpace(rawURL))
	host := strings.ToLower(u.Hostname())
	path := u.Path
	query := u.Query().Get("search_query")

	if id := watchID(host, path, u.Query().Get("v")); id != "" {
		return enhanceWatch(ctx, id, htmlBytes, netClient)
	}
	if strings.HasPrefix(path, "/watch") || host == "youtu.be" {
		return htmlBytes, false
	}

	data := parseAssigned(htmlBytes, dataMarkers)
	videos := collectVideos(data, maxFeedVideos)
	isSearch := strings.HasPrefix(path, "/results")
	if len(videos) == 0 && netClient != nil {
		switch {
		case isSearch && query != "":
			videos = innerTubeSearch(ctx, netClient, query)
		case path == "" || path == "/" || strings.HasPrefix(path, "/feed/"):
			videos = innerTubeHome(ctx, netClient)
		}
	}
	if len(videos) == 0 {
		return htmlBytes, false
	}
	heading := "Recommended"
	switch {
	case isSearch:
		heading = "Results for \"" + query + "\""
	case strings.HasPrefix(path, "/feed/trending"):
		heading = "Trending"
	case strings.HasPrefix(path, "/@") || strings.HasPrefix(path, "/channel/") || strings.HasPrefix(path, "/c/"):
		heading = "Channel videos"
	}
	title := "YouTube"
	if query != "" {
		title = query + " - YouTube"
	}
	var b strings.Builder
	b.WriteString(`<h1 class="yt-heading">` + html.EscapeString(heading) + `</h1><section class="yt-grid">`)
	for _, v := range videos {
		writeCard(&b, v)
	}
	b.WriteString(`</section>`)
	return []byte(wrapPage(title, query, b.String())), true
}

func watchID(host, path, v string) string {
	var id string
	switch {
	case host == "youtu.be":
		id = strings.Trim(path, "/")
	case path == "/watch" || strings.HasPrefix(path, "/watch/"):
		id = v
	case strings.HasPrefix(path, "/shorts/"):
		id = strings.Trim(strings.TrimPrefix(path, "/shorts/"), "/")
	}
	if videoIDRe.MatchString(id) {
		return id
	}
	return ""
}

func enhanceWatch(ctx context.Context, id string, htmlBytes []byte, nc types.NetClient) ([]byte, bool) {
	player := parseAssigned(htmlBytes, playerMarkers)
	data := parseAssigned(htmlBytes, dataMarkers)
	d := detailsFromPlayer(player)
	mergeDetailsFromData(&d, data)
	related := collectVideos(data, maxRelatedVideos+1)

	if nc != nil {
		if d.Title == "" {
			if p := innerTubePost(ctx, nc, "player", map[string]any{"videoId": id}); p != nil {
				pd := detailsFromPlayer(p)
				fillDetails(&d, pd)
			}
		}
		if d.Title == "" || len(related) == 0 || d.Channel == "" {
			if n := innerTubePost(ctx, nc, "next", map[string]any{"videoId": id}); n != nil {
				mergeDetailsFromData(&d, n)
				if len(related) == 0 {
					related = collectVideos(n, maxRelatedVideos+1)
				}
			}
		}
	}
	var rel []ytVideo
	for _, v := range related {
		if v.ID != id && len(rel) < maxRelatedVideos {
			rel = append(rel, v)
		}
	}
	if d.Title == "" && len(rel) == 0 {
		return htmlBytes, false
	}
	title := d.Title
	if title == "" {
		title = "Video " + id
	}
	playURL := "https://www.youtube.com/watch?v=" + id
	poster := "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
	var b strings.Builder
	b.WriteString(`<section class="yt-watch-hero">`)
	b.WriteString(`<video class="yt-player" width="640" height="360" poster="` + poster + `" data-cobalt-play="` + playURL + `"></video>`)
	b.WriteString(`<button class="yt-play" type="button" data-cobalt-play="` + playURL + `">&#9654; Play in Native Player (mpv)</button>`)
	b.WriteString(`<h1>` + html.EscapeString(title) + `</h1>`)
	var meta []string
	if d.Channel != "" {
		meta = append(meta, channelLink(d.Channel, d.ChannelURL))
	}
	for _, s := range []string{d.Views, d.Published, d.Duration} {
		if s != "" {
			meta = append(meta, html.EscapeString(s))
		}
	}
	b.WriteString(`<p class="yt-meta">` + strings.Join(meta, " &middot; ") + `</p>`)
	if d.Description != "" {
		desc := d.Description
		if r := []rune(desc); len(r) > 1500 {
			desc = string(r[:1497]) + "..."
		}
		b.WriteString(`<p class="yt-desc">` + html.EscapeString(desc) + `</p>`)
	}
	b.WriteString(`</section>`)
	if len(rel) > 0 {
		b.WriteString(`<h2 class="yt-heading">Related Videos</h2><section class="yt-grid">`)
		for _, v := range rel {
			writeCard(&b, v)
		}
		b.WriteString(`</section>`)
	}
	return []byte(wrapPage(title+" - YouTube", "", b.String())), true
}

func fillDetails(d *ytDetails, o ytDetails) {
	if d.Title == "" {
		d.Title = o.Title
	}
	if d.Channel == "" {
		d.Channel, d.ChannelURL = o.Channel, o.ChannelURL
	}
	if d.Views == "" {
		d.Views = o.Views
	}
	if d.Published == "" {
		d.Published = o.Published
	}
	if d.Duration == "" {
		d.Duration = o.Duration
	}
	if d.Description == "" {
		d.Description = o.Description
	}
}

func detailsFromPlayer(p any) ytDetails {
	var d ytDetails
	m, _ := p.(map[string]any)
	vd, _ := m["videoDetails"].(map[string]any)
	if vd == nil {
		return d
	}
	d.Title = str(vd["title"])
	d.Channel = str(vd["author"])
	if cid := str(vd["channelId"]); channelPathRe.MatchString("/channel/" + cid) {
		d.ChannelURL = "https://www.youtube.com/channel/" + cid
	}
	if vc := str(vd["viewCount"]); vc != "" {
		d.Views = commaNumber(vc) + " views"
	}
	d.Duration = formatSeconds(str(vd["lengthSeconds"]))
	d.Description = str(vd["shortDescription"])
	return d
}

func mergeDetailsFromData(d *ytDetails, data any) {
	if data == nil {
		return
	}
	var prim, sec map[string]any
	walk(data, 0, func(k string, v any) bool {
		mv, ok := v.(map[string]any)
		if !ok {
			return true
		}
		if k == "videoPrimaryInfoRenderer" && prim == nil {
			prim = mv
		}
		if k == "videoSecondaryInfoRenderer" && sec == nil {
			sec = mv
		}
		return prim == nil || sec == nil
	})
	if prim != nil {
		if d.Title == "" {
			d.Title = text(prim["title"])
		}
		if vc := dig(prim, "viewCount", "videoViewCountRenderer"); vc != nil && d.Views == "" {
			m := vc.(map[string]any)
			d.Views = firstNonEmpty(text(m["viewCount"]), text(m["shortViewCount"]))
		}
		if d.Published == "" {
			d.Published = text(prim["dateText"])
		}
	}
	if sec != nil {
		if o, ok := dig(sec, "owner", "videoOwnerRenderer").(map[string]any); ok {
			if d.Channel == "" {
				d.Channel = text(o["title"])
			}
			if d.ChannelURL == "" {
				d.ChannelURL = channelFromRuns(o["title"])
			}
		}
		if d.Description == "" {
			d.Description = firstNonEmpty(text(sec["attributedDescription"]), text(sec["description"]))
		}
	}
}

// ---- InnerTube ----

func innerTubePost(ctx context.Context, nc types.NetClient, endpoint string, extra map[string]any) any {
	body := map[string]any{
		"context": map[string]any{"client": map[string]any{
			"clientName": "WEB", "clientVersion": innerTubeVersion, "hl": "en", "gl": "US",
		}},
	}
	for k, v := range extra {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := nc.Fetch(cctx, &types.FetchRequest{
		URL:         innerTubeBase + endpoint + "?prettyPrint=false",
		Method:      "POST",
		Body:        raw,
		ContentType: "application/json",
		Accept:      "application/json",
		Referer:     "https://www.youtube.com/",
		Timeout:     20 * time.Second,
	})
	if err != nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var out any
	if json.Unmarshal(resp.Body, &out) != nil {
		return nil
	}
	return out
}

func innerTubeBrowse(ctx context.Context, nc types.NetClient, browseID string) []ytVideo {
	return collectVideos(innerTubePost(ctx, nc, "browse", map[string]any{"browseId": browseID}), maxFeedVideos)
}

func innerTubeSearch(ctx context.Context, nc types.NetClient, q string) []ytVideo {
	return collectVideos(innerTubePost(ctx, nc, "search", map[string]any{"query": q}), maxFeedVideos)
}

func mergeUniqueVideos(dst, src []ytVideo, limit int) []ytVideo {
	seen := make(map[string]bool, len(dst))
	for _, v := range dst {
		seen[v.ID] = true
	}
	for _, v := range src {
		if len(dst) >= limit {
			break
		}
		if !seen[v.ID] {
			seen[v.ID] = true
			dst = append(dst, v)
		}
	}
	return dst
}

func innerTubeHome(ctx context.Context, nc types.NetClient) []ytVideo {
	out := innerTubeBrowse(ctx, nc, "FEtrending")
	if len(out) >= minFeedVideos {
		return out
	}
	out = mergeUniqueVideos(out, innerTubeBrowse(ctx, nc, "FEexplore"), maxFeedVideos)
	if len(out) >= minFeedVideos {
		return out
	}
	for _, q := range []string{"trending", "technology", "music", "gaming"} {
		out = mergeUniqueVideos(out, innerTubeSearch(ctx, nc, q), maxFeedVideos)
		if len(out) >= minFeedVideos {
			break
		}
	}
	return out
}

// ---- JSON extraction ----

func parseAssigned(src []byte, markers []string) any {
	s := string(src)
	for _, mk := range markers {
		i := strings.Index(s, mk)
		if i < 0 {
			continue
		}
		rest := s[i+len(mk):]
		j := strings.IndexByte(rest, '{')
		if j < 0 || strings.TrimSpace(rest[:j]) != "" {
			continue
		}
		end := balancedEnd(rest, j)
		if end < 0 {
			continue
		}
		var out any
		if json.Unmarshal([]byte(rest[j:end+1]), &out) == nil {
			return out
		}
	}
	return nil
}

// balancedEnd returns the index of the '}' matching the '{' at start, string-aware.
func balancedEnd(s string, start int) int {
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// walk visits every map entry / array element depth-first up to maxJSONDepth.
// visit returns false to stop the whole walk.
func walk(n any, depth int, visit func(key string, v any) bool) bool {
	if depth > maxJSONDepth {
		return true
	}
	switch t := n.(type) {
	case map[string]any:
		for k, v := range t {
			if !visit(k, v) {
				return false
			}
			if !walk(v, depth+1, visit) {
				return false
			}
		}
	case []any:
		for _, v := range t {
			if !walk(v, depth+1, visit) {
				return false
			}
		}
	}
	return true
}

func collectVideos(root any, max int) []ytVideo {
	if root == nil {
		return nil
	}
	var out []ytVideo
	seen := map[string]bool{}
	add := func(v *ytVideo) {
		if v != nil && !seen[v.ID] && len(out) < max {
			seen[v.ID] = true
			out = append(out, *v)
		}
	}
	// Ordered walk (maps are unordered, but arrays keep feed order); walk arrays/maps manually.
	var rec func(n any, depth int)
	rec = func(n any, depth int) {
		if depth > maxJSONDepth || len(out) >= max {
			return
		}
		switch t := n.(type) {
		case []any:
			for _, v := range t {
				rec(v, depth+1)
			}
		case map[string]any:
			for _, k := range []string{"videoRenderer", "gridVideoRenderer", "compactVideoRenderer"} {
				if r, ok := t[k].(map[string]any); ok {
					add(videoFromRenderer(r, false))
				}
			}
			if r, ok := t["reelItemRenderer"].(map[string]any); ok {
				add(videoFromRenderer(r, true))
			}
			if r, ok := t["lockupViewModel"].(map[string]any); ok {
				add(videoFromLockup(r))
			}
			for k, v := range t {
				switch k {
				case "videoRenderer", "gridVideoRenderer", "compactVideoRenderer", "reelItemRenderer", "lockupViewModel":
					continue
				}
				rec(v, depth+1)
			}
		}
	}
	rec(root, 0)
	return out
}

func videoFromRenderer(r map[string]any, reel bool) *ytVideo {
	id := str(r["videoId"])
	if !videoIDRe.MatchString(id) {
		return nil
	}
	title := firstNonEmpty(text(r["title"]), text(r["headline"]))
	if title == "" {
		return nil
	}
	v := &ytVideo{ID: id, Title: title}
	for _, k := range []string{"ownerText", "longBylineText", "shortBylineText"} {
		if t := text(r[k]); t != "" {
			v.Channel = t
			v.ChannelURL = channelFromRuns(r[k])
			break
		}
	}
	v.Views = firstNonEmpty(text(r["shortViewCountText"]), text(r["viewCountText"]))
	v.Published = text(r["publishedTimeText"])
	v.Duration = text(r["lengthText"])
	if v.Duration == "" && reel {
		v.Duration = "Short"
	}
	return v
}

func videoFromLockup(r map[string]any) *ytVideo {
	id := str(r["contentId"])
	if !videoIDRe.MatchString(id) {
		return nil
	}
	if ct := str(r["contentType"]); ct != "" && ct != "LOCKUP_CONTENT_TYPE_VIDEO" {
		return nil
	}
	meta, _ := dig(r, "metadata", "lockupMetadataViewModel").(map[string]any)
	if meta == nil {
		return nil
	}
	title := text(meta["title"])
	if title == "" {
		return nil
	}
	v := &ytVideo{ID: id, Title: title}
	rows, _ := dig(meta, "metadata", "contentMetadataViewModel", "metadataRows").([]any)
	part := func(row, idx int) string {
		if row >= len(rows) {
			return ""
		}
		rm, _ := rows[row].(map[string]any)
		ps, _ := rm["metadataParts"].([]any)
		if idx >= len(ps) {
			return ""
		}
		pm, _ := ps[idx].(map[string]any)
		return text(pm["text"])
	}
	v.Channel, v.Views, v.Published = part(0, 0), part(1, 0), part(1, 1)
	overlays, _ := dig(r, "contentImage", "thumbnailViewModel", "overlays").([]any)
	for _, o := range overlays {
		badges, _ := dig(o, "thumbnailOverlayBadgeViewModel", "thumbnailBadges").([]any)
		if len(badges) > 0 {
			if t := str(dig(badges[0], "thumbnailBadgeViewModel", "text")); t != "" {
				v.Duration = t
				break
			}
		}
	}
	return v
}

func channelFromRuns(n any) string {
	m, _ := n.(map[string]any)
	runs, _ := m["runs"].([]any)
	if len(runs) == 0 {
		return ""
	}
	p := str(dig(runs[0], "navigationEndpoint", "browseEndpoint", "canonicalBaseUrl"))
	if channelPathRe.MatchString(p) {
		return "https://www.youtube.com" + p
	}
	return ""
}

func dig(n any, keys ...string) any {
	for _, k := range keys {
		m, ok := n.(map[string]any)
		if !ok {
			return nil
		}
		n = m[k]
	}
	return n
}

func str(n any) string {
	s, _ := n.(string)
	return s
}

func text(n any) string {
	switch t := n.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		if s := str(t["simpleText"]); s != "" {
			return strings.TrimSpace(s)
		}
		if s := str(t["content"]); s != "" {
			return strings.TrimSpace(s)
		}
		if runs, ok := t["runs"].([]any); ok {
			var b strings.Builder
			for _, r := range runs {
				if rm, ok := r.(map[string]any); ok {
					b.WriteString(str(rm["text"]))
				}
			}
			return strings.TrimSpace(b.String())
		}
	}
	return ""
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func commaNumber(s string) string {
	if _, err := strconv.ParseUint(s, 10, 64); err != nil {
		return s
	}
	var out []byte
	for i := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}

func formatSeconds(s string) string {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return ""
	}
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n%3600/60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// ---- rendering ----

func channelLink(name, u string) string {
	if u != "" {
		return `<a href="` + html.EscapeString(u) + `">` + html.EscapeString(name) + `</a>`
	}
	return html.EscapeString(name)
}

func writeCard(b *strings.Builder, v ytVideo) {
	watch := "https://www.youtube.com/watch?v=" + v.ID
	thumb := "https://i.ytimg.com/vi/" + v.ID + "/hqdefault.jpg"
	t := html.EscapeString(v.Title)
	var meta []string
	if v.Channel != "" {
		meta = append(meta, channelLink(v.Channel, v.ChannelURL))
	}
	if v.Views != "" {
		meta = append(meta, html.EscapeString(v.Views))
	}
	if v.Published != "" {
		meta = append(meta, html.EscapeString(v.Published))
	}
	dur := ""
	if v.Duration != "" {
		dur = `<span class="yt-dur">` + html.EscapeString(v.Duration) + `</span>`
	}
	b.WriteString(`<article class="yt-card"><a href="` + watch + `"><img class="yt-thumb" src="` + thumb +
		`" width="320" height="180" alt="` + t + `"></a><h3 class="yt-title"><a href="` + watch + `">` + t +
		`</a>` + dur + `</h3><p class="yt-meta">` + strings.Join(meta, " &middot; ") + `</p></article>`)
}

const ytStyle = `body{margin:0;padding:0;background:#0f0f0f;color:#f1f1f1;font-family:sans-serif;font-size:15px;line-height:1.5;}
a{color:#3ea6ff;text-decoration:none;}a:hover{text-decoration:underline;}
.yt-header{background:linear-gradient(180deg,#181818,#0f0f0f);border-bottom:1px solid #272727;padding:12px 20px;display:flex;align-items:center;gap:16px;flex-wrap:wrap;}
.yt-brand{display:inline-block;white-space:nowrap;flex-shrink:0;padding:5px 14px;background:linear-gradient(135deg,#ff1a1a,#cc0000);color:#ffffff;border-radius:8px;font-size:16px;font-weight:bold;box-shadow:0 2px 6px rgba(255,0,0,0.3);}
.yt-search{display:flex;gap:8px;flex:1;max-width:620px;margin:0 auto;}
.yt-search input[type=text]{flex:1;min-width:180px;padding:8px 14px;background:#121212;color:#f1f1f1;border:1px solid #303030;border-radius:20px;font-size:14px;}
.yt-search input[type=submit]{padding:8px 16px;background:#272727;color:#f1f1f1;border:1px solid #303030;border-radius:20px;font-size:14px;font-weight:bold;}
.yt-cats{padding:10px 20px;display:flex;gap:10px;flex-wrap:wrap;border-bottom:1px solid #272727;background:#0f0f0f;}
.yt-cats a{display:inline-block;padding:6px 14px;background:#272727;color:#f1f1f1;border-radius:8px;font-size:14px;}
.yt-main{max-width:1480px;margin:0 auto;padding:20px;}
.yt-heading{margin:0 0 16px 0;font-size:20px;color:#ffffff;}
.yt-grid{display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 20px;}
.yt-card{background:#181818;border-radius:12px;padding:10px;box-shadow:0 2px 8px rgba(0,0,0,0.5);}
.yt-thumb{display:block;width:100%;object-fit:cover;border-radius:12px;background:#000000;margin-bottom:10px;}
.yt-title{margin:0 0 6px 0;font-size:15px;line-height:1.35;}.yt-title a{color:#ffffff;}
.yt-meta{margin:0;font-size:13px;color:#aaaaaa;}
.yt-dur{display:inline-block;margin-left:6px;padding:1px 6px;background:#000000;color:#ffffff;border-radius:4px;font-size:12px;}
.yt-watch-hero{background:#181818;border-radius:12px;padding:18px;margin-bottom:24px;box-shadow:0 4px 14px rgba(0,0,0,0.55);}
.yt-watch-hero h1{margin:14px 0 8px 0;font-size:22px;color:#ffffff;}
.yt-player{display:block;width:100%;max-width:854px;height:480px;background:#000000;border-radius:12px;object-fit:cover;}
.yt-play{display:inline-block;margin:12px 0;padding:12px 22px;background:linear-gradient(135deg,#ff1a1a,#cc0000);color:#ffffff;border:none;border-radius:24px;font-size:16px;font-weight:bold;box-shadow:0 4px 12px rgba(255,0,0,0.35);}
.yt-desc{margin:12px 0 0 0;padding:12px;background:#272727;border-radius:12px;color:#f1f1f1;font-size:14px;white-space:pre-wrap;}`

func wrapPage(title, query, body string) string {
	return `<!doctype html><html lang="en" data-cobalt-youtube="1"><head><meta charset="utf-8"><title>` +
		html.EscapeString(title) + `</title><style>` + ytStyle + `</style></head><body>` +
		`<header class="yt-header"><a class="yt-brand" href="https://www.youtube.com/">&#9654; YouTube</a>` +
		`<form class="yt-search" action="https://www.youtube.com/results" method="GET">` +
		`<input type="text" name="search_query" value="` + html.EscapeString(query) + `" placeholder="Search YouTube...">` +
		`<input type="submit" value="Search"></form></header>` +
		`<nav class="yt-cats"><a href="https://www.youtube.com/feed/trending">Trending</a>` +
		`<a href="https://www.youtube.com/results?search_query=music">Music</a>` +
		`<a href="https://www.youtube.com/results?search_query=gaming">Gaming</a>` +
		`<a href="https://www.youtube.com/results?search_query=tech">Tech</a>` +
		`<a href="https://www.youtube.com/results?search_query=news">News</a></nav>` +
		`<main class="yt-main">` + body + `</main></body></html>`
}
