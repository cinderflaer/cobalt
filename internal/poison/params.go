package poison

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

const (
	alnum   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	urlsafe = alnum + "-_"
	hexs    = "0123456789abcdef"
)

func randInt(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func randStr(set string, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = set[randInt(len(set))]
	}
	return string(b)
}

var exactParams = map[string]struct{}{}

func init() {
	for _, k := range []string{"fbclid", "gclid", "gbraid", "wbraid", "dclid", "msclkid", "mc_eid", "mc_cid", "yclid",
		"twclid", "ttclid", "li_fat_id", "igshid", "_ga", "_gl", "_hsenc", "_hsmi", "mkt_tok", "vero_id",
		"ref_src", "ref_url", "epik", "scid"} {
		exactParams[k] = struct{}{}
	}
}

func isTrackingParam(k string) bool {
	k = strings.ToLower(k)
	if _, ok := exactParams[k]; ok {
		return true
	}
	return strings.HasPrefix(k, "utm_") || strings.HasPrefix(k, "pk_") || strings.HasPrefix(k, "mtm_")
}

func noiseParamValue(k string) string {
	k = strings.ToLower(k)
	switch {
	case k == "_ga":
		return fmt.Sprintf("GA1.1.%d.%d", 100000000+randInt(900000000), time.Now().Unix()-int64(randInt(86400*90)))
	case k == "_gl":
		return "1*" + randStr(alnum, 6) + "*_ga*" + randStr(urlsafe, 22)
	case k == "fbclid":
		return "IwAR" + randStr(urlsafe, 40)
	case k == "gclid" || k == "gbraid" || k == "wbraid" || k == "dclid":
		return "Cj0KCQ" + randStr(urlsafe, 40)
	case k == "msclkid" || k == "mc_eid" || k == "mc_cid" || k == "vero_id" || k == "scid":
		return randStr(hexs, 32)
	case k == "ttclid" || k == "twclid" || k == "yclid" || k == "li_fat_id" || k == "igshid" || k == "epik":
		return randStr(urlsafe, 24)
	case k == "ref_src":
		return "twsrc%5Etfw"[:0] + "twsrc"
	case k == "ref_url":
		return "https://example.com/"
	case strings.HasPrefix(k, "utm_"):
		words := []string{"newsletter", "social", "direct", "organic", "weekly", "summer", "promo", "blog", "referral", "email"}
		return words[randInt(len(words))]
	}
	return randStr(alnum, 16)
}

// PoisonURLParams replaces tracking parameter values with plausible noise,
// preserving all other parameters and their order.
func PoisonURLParams(rawURL string) (string, []string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return rawURL, nil, false
	}
	parts := strings.Split(u.RawQuery, "&")
	var actions []string
	for i, p := range parts {
		if p == "" {
			continue
		}
		k, _, hasEq := strings.Cut(p, "=")
		dk, err := url.QueryUnescape(k)
		if err != nil {
			dk = k
		}
		if !isTrackingParam(dk) {
			continue
		}
		_ = hasEq
		parts[i] = k + "=" + url.QueryEscape(noiseParamValue(dk))
		actions = append(actions, "poisoned param "+dk)
	}
	if len(actions) == 0 {
		return rawURL, nil, false
	}
	u.RawQuery = strings.Join(parts, "&")
	return u.String(), actions, true
}

// NormalizeReferer reduces referer leakage for a request to targetURL.
func NormalizeReferer(targetURL, rawReferer string) (string, bool) {
	if rawReferer == "" {
		return "", false
	}
	ref, err := url.Parse(rawReferer)
	if err != nil || ref.Host == "" {
		return "", true
	}
	tgt, terr := url.Parse(targetURL)
	if terr != nil {
		return "", true
	}
	if ref.Scheme == "https" && tgt.Scheme == "http" {
		return "", true
	}
	if ok, _ := IsTrackerURL(targetURL); ok {
		return "", true
	}
	if !strings.EqualFold(ref.Scheme, tgt.Scheme) || !strings.EqualFold(ref.Host, tgt.Host) {
		o := ref.Scheme + "://" + ref.Host + "/"
		return o, o != rawReferer
	}
	ref.Fragment = ""
	if cleaned, _, ch := PoisonURLParams(ref.String()); ch {
		// strip rather than noise for referers
		q := ref.Query()
		for k := range q {
			if isTrackingParam(k) {
				q.Del(k)
			}
		}
		ref.RawQuery = q.Encode()
		_ = cleaned
		return ref.String(), true
	}
	if s := ref.String(); s != rawReferer {
		return s, true
	}
	return rawReferer, false
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return ""
}
