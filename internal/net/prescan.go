package net

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Subresource is a discovered subresource URL.
type Subresource struct {
	URL  string
	Kind ResourceKind
}

// PreScanSubresources tokenizes HTML and returns de-duplicated, absolute
// stylesheet/image subresources in document order.
// MaxPrescanSubresources bounds how many subresources one document can queue.
const MaxPrescanSubresources = 512

func PreScanSubresources(htmlBytes []byte, baseURL string) []Subresource {
	base, _ := url.Parse(baseURL)
	type raw struct {
		u string
		k ResourceKind
	}
	var found []raw
	baseSeen := false
	z := html.NewTokenizer(bytes.NewReader(htmlBytes))
loop:
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if !hasAttr {
			continue
		}
		tag := string(name)
		if tag != "base" && tag != "link" && tag != "img" {
			continue
		}
		attrs := make(map[string]string, 4)
		for {
			k, v, more := z.TagAttr()
			ks := strings.ToLower(string(k))
			if _, dup := attrs[ks]; !dup {
				attrs[ks] = string(v)
			}
			if !more {
				break
			}
		}
		switch tag {
		case "base":
			if !baseSeen && attrs["href"] != "" {
				if b, err := url.Parse(strings.TrimSpace(attrs["href"])); err == nil {
					if base != nil {
						b = base.ResolveReference(b)
					}
					base, baseSeen = b, true
				}
			}
		case "link":
			href := strings.TrimSpace(attrs["href"])
			if href == "" {
				continue
			}
			rels := strings.Fields(strings.ToLower(attrs["rel"]))
			has := func(s string) bool {
				for _, r := range rels {
					if r == s {
						return true
					}
				}
				return false
			}
			switch {
			case has("stylesheet"):
				found = append(found, raw{href, ResourceStylesheet})
			case has("preload"):
				switch strings.ToLower(attrs["as"]) {
				case "style":
					found = append(found, raw{href, ResourceStylesheet})
				case "image":
					found = append(found, raw{href, ResourceImage})
				}
			case has("icon"): // covers "shortcut icon"
				found = append(found, raw{href, ResourceImage})
			}
		case "img":
			src := strings.TrimSpace(attrs["src"])
			if src == "" {
				src = firstSrcset(attrs["srcset"])
			}
			if src != "" {
				found = append(found, raw{src, ResourceImage})
			}
			if len(found) >= 8*MaxPrescanSubresources {
				break loop
			}
		}
	}
	seen := map[string]bool{}
	var out []Subresource
	for _, f := range found {
		lu := strings.ToLower(f.u)
		if strings.HasPrefix(f.u, "#") || strings.HasPrefix(lu, "data:") ||
			strings.HasPrefix(lu, "javascript:") || strings.HasPrefix(lu, "mailto:") {
			continue
		}
		u, err := url.Parse(f.u)
		if err != nil {
			continue
		}
		if base != nil {
			u = base.ResolveReference(u)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		u.Fragment = ""
		s := u.String()
		if seen[s] {
			continue
		}
		if len(out) >= MaxPrescanSubresources {
			break
		}
		seen[s] = true
		out = append(out, Subresource{URL: s, Kind: f.k})
	}
	return out
}

func firstSrcset(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	first := strings.Split(s, ",")[0]
	f := strings.Fields(first)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}
