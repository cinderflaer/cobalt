package svg

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"strings"
	"testing"

	"github.com/cinderflaer/cobalt/internal/types"
)

func decodePNG(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("png decode: %v", err)
	}
	return img
}

func px(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

const redRect = `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10" viewBox="0 0 20 10"><rect width="20" height="10" fill="#ff0000"/></svg>`

func TestBasicShapes(t *testing.T) {
	b, w, h, err := RasterizeSVG([]byte(redRect), 0, 0, types.Color{})
	if err != nil || w != 20 || h != 10 {
		t.Fatalf("got %d %d %v", w, h, err)
	}
	if c := px(decodePNG(t, b), 10, 5); c.R != 255 || c.G != 0 || c.A != 255 {
		t.Fatalf("pixel %v", c)
	}
	path := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path d="M0 0 L10 0 L10 10 L0 10 Z" fill="blue"/><circle cx="5" cy="5" r="2" fill="lime"/></svg>`
	b, _, _, err = RasterizeSVG([]byte(path), 20, 20, types.Color{})
	if err != nil {
		t.Fatal(err)
	}
	img := decodePNG(t, b)
	if c := px(img, 2, 2); c.B != 255 {
		t.Fatalf("path pixel %v", c)
	}
	if c := px(img, 10, 10); c.G < 200 {
		t.Fatalf("circle pixel %v", c)
	}
}

func TestCurrentColor(t *testing.T) {
	for _, attr := range []string{"currentColor", "currentcolor", "CURRENTCOLOR"} {
		s := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><rect width="4" height="4" fill="` + attr + `"/></svg>`
		b, _, _, err := RasterizeSVG([]byte(s), 4, 4, types.Color{R: 0, G: 128, B: 255, A: 255})
		if err != nil {
			t.Fatal(err)
		}
		if c := px(decodePNG(t, b), 2, 2); c.R != 0 || c.G != 128 || c.B != 255 {
			t.Fatalf("%s: %v", attr, c)
		}
	}
	s := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><rect width="4" height="4" fill="currentColor"/></svg>`
	b, _, _, _ := RasterizeSVG([]byte(s), 4, 4, types.Color{})
	if c := px(decodePNG(t, b), 2, 2); c.R != 0 || c.G != 0 || c.B != 0 || c.A != 255 {
		t.Fatalf("default black: %v", c)
	}
}

func TestSizing(t *testing.T) {
	vb := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"><rect width="40" height="20"/></svg>`
	_, w, h, err := RasterizeSVG([]byte(vb), 0, 0, types.Color{})
	if err != nil || w != 40 || h != 20 {
		t.Fatalf("intrinsic %d %d %v", w, h, err)
	}
	_, w, h, _ = RasterizeSVG([]byte(vb), 80, 0, types.Color{})
	if w != 80 || h != 40 {
		t.Fatalf("width only %d %d", w, h)
	}
	_, w, h, _ = RasterizeSVG([]byte(vb), 0, 10, types.Color{})
	if w != 20 || h != 10 {
		t.Fatalf("height only %d %d", w, h)
	}
	_, w, h, _ = RasterizeSVG([]byte(vb), 7, 9, types.Color{})
	if w != 7 || h != 9 {
		t.Fatalf("both %d %d", w, h)
	}
	nov := `<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`
	_, w, h, err = RasterizeSVG([]byte(nov), 0, 0, types.Color{})
	if err != nil || w != 32 || h != 32 {
		t.Fatalf("default %d %d %v", w, h, err)
	}
	// missing xmlns gets added
	_, w, h, err = RasterizeSVG([]byte(`<svg viewBox="0 0 8 6"><rect width="8" height="6"/></svg>`), 0, 0, types.Color{})
	if err != nil || w != 8 || h != 6 {
		t.Fatalf("no xmlns %d %d %v", w, h, err)
	}
}

func TestClamp(t *testing.T) {
	_, w, h, err := RasterizeSVG([]byte(redRect), 4096, 2048, types.Color{})
	if err != nil || w != 1024 || h != 512 {
		t.Fatalf("clamp %d %d %v", w, h, err)
	}
	_, w, h, _ = RasterizeSVG([]byte(redRect), 100000, 0, types.Color{})
	if w > 1024 || h > 1024 || w < 1 || h < 1 {
		t.Fatalf("clamp2 %d %d", w, h)
	}
	_, w, h, _ = RasterizeSVG([]byte(redRect), 1, 1, types.Color{})
	if w != 1 || h != 1 {
		t.Fatalf("min %d %d", w, h)
	}
}

func TestLowercaseHTML5Normalization(t *testing.T) {
	s := `<svg viewbox="0 0 10 10" preserveaspectratio="none"><defs><lineargradient id="g" gradientunits="objectBoundingBox" x1="0" x2="1" y1="0" y2="0"><stop offset="0" stop-color="#ff0000"/><stop offset="1" stop-color="#ff0000"/></lineargradient></defs><rect width="10" height="10" fill="url(#g)"/></svg>`
	b, w, h, err := RasterizeSVG([]byte(s), 0, 0, types.Color{})
	if err != nil || w != 10 || h != 10 {
		t.Fatalf("%d %d %v", w, h, err)
	}
	if c := px(decodePNG(t, b), 5, 5); c.R < 250 || c.G != 0 {
		t.Fatalf("gradient pixel %v", c)
	}
	n := preprocess(`<svg><radialgradient gradienttransform="x" spreadmethod="pad"></radialgradient><clippath></clippath></svg>`, types.Color{})
	for _, want := range []string{"radialGradient", "gradientTransform", "spreadMethod", "clipPath", `xmlns="http://www.w3.org/2000/svg"`} {
		if !strings.Contains(n, want) {
			t.Errorf("missing %s in %s", want, n)
		}
	}
}

func TestSizeLimit(t *testing.T) {
	big := append([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`), bytes.Repeat([]byte(" "), 2*1024*1024)...)
	if _, _, _, err := RasterizeSVG(big, 10, 10, types.Color{}); err == nil {
		t.Fatal("expected size rejection")
	}
	if _, _, _, err := RasterizeSVG(nil, 10, 10, types.Color{}); err == nil {
		t.Fatal("expected empty rejection")
	}
}

func TestSecurityRejections(t *testing.T) {
	cases := map[string]string{
		"entity":      `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg">&x;</svg>`,
		"entity-lc":   `<!doctype svg [<!entity a "b">]><svg/>`,
		"doctype-sys": `<!DOCTYPE svg SYSTEM "http://evil/x.dtd"><svg/>`,
		"doctype-pub": `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "x.dtd"><svg/>`,
		"image-file":  `<svg xmlns="http://www.w3.org/2000/svg"><image href="file:///etc/passwd"/></svg>`,
		"image-xlink": `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="http://x/y.png"/></svg>`,
		"feimage":     `<svg xmlns="http://www.w3.org/2000/svg"><filter><feImage href="x"/></filter></svg>`,
		"use":         `<svg xmlns="http://www.w3.org/2000/svg"><use href="#a"/></svg>`,
		"href-js":     `<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"><rect width="1" height="1"/></a></svg>`,
		"href-cobalt": `<svg xmlns="http://www.w3.org/2000/svg"><a href="cobalt://x"><rect width="1" height="1"/></a></svg>`,
		"href-proto":  `<svg xmlns="http://www.w3.org/2000/svg"><a href="//evil/x"><rect width="1" height="1"/></a></svg>`,
		"href-ftp":      `<svg xmlns="http://www.w3.org/2000/svg"><a href='ftp://evil/x'><rect width="1" height="1"/></a></svg>`,
		"href-unquoted": `<svg xmlns="http://www.w3.org/2000/svg"><a href=file:///etc/passwd><rect width="1" height="1"/></a></svg>`,
	}
	for name, s := range cases {
		if _, _, _, err := RasterizeSVG([]byte(s), 10, 10, types.Color{}); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestFragmentHrefAllowed(t *testing.T) {
	s := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><defs><linearGradient id="g1"><stop offset="0" stop-color="red"/></linearGradient><linearGradient id="g2" href="#g1"/></defs><rect width="4" height="4" fill="url(#g1)"/></svg>`
	if _, _, _, err := RasterizeSVG([]byte(s), 4, 4, types.Color{}); err != nil {
		t.Fatal(err)
	}
}

func TestScriptForeignObjectStripped(t *testing.T) {
	s := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><script>alert(1)</script><script src="x"/><foreignObject><div>hi</div></foreignObject><rect width="4" height="4" fill="red"/></svg>`
	b, _, _, err := RasterizeSVG([]byte(s), 4, 4, types.Color{})
	if err != nil {
		t.Fatal(err)
	}
	if c := px(decodePNG(t, b), 2, 2); c.R != 255 {
		t.Fatalf("%v", c)
	}
	if out := preprocess(s, types.Color{}); strings.Contains(out, "script") || strings.Contains(out, "foreignObject") {
		t.Fatalf("not stripped: %s", out)
	}
}

func TestMalformedNoPanic(t *testing.T) {
	inputs := []string{
		`<svg`, `not xml at all`, `<svg xmlns="http://www.w3.org/2000/svg"><path d="M 0 0 L"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 0"><rect/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="a b c d"><circle r="-5"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1e308 1e308"><rect width="1e308" height="1e308" stroke="red" stroke-dasharray="0.0001"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0 A 0 0 0 0 0 NaN NaN"/><g transform="matrix(nan 0 0 0 0 0)"/></svg>`,
		strings.Repeat("<g>", 5000),
	}
	for _, s := range inputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic on %.40q: %v", s, r)
				}
			}()
			_, _, _, _ = RasterizeSVG([]byte(s), 16, 16, types.Color{})
		}()
	}
}

func encPNG(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDataURI(t *testing.T) {
	cc := types.Color{R: 1, G: 2, B: 3, A: 255}
	b64 := base64.StdEncoding.EncodeToString([]byte(redRect))

	// SVG base64, with whitespace and missing padding
	for _, u := range []string{
		"data:image/svg+xml;base64," + b64,
		"data:image/svg+xml;base64," + strings.TrimRight(b64, "="),
		"data:image/svg+xml;base64," + b64[:10] + "\n " + b64[10:],
		"DATA:IMAGE/SVG+XML;BASE64," + b64,
	} {
		out, ok := DecodeDataURIImage(u, 0, 0, cc)
		if !ok {
			t.Fatalf("svg b64 failed: %.50s", u)
		}
		if img := decodePNG(t, out); img.Bounds().Dx() != 20 {
			t.Fatalf("width %d", img.Bounds().Dx())
		}
	}
	// URL encoded variants
	esc := url.PathEscape(redRect)
	for _, u := range []string{
		"data:image/svg+xml," + esc,
		"data:image/svg+xml;charset=utf-8," + esc,
		"data:image/svg+xml;utf8," + redRect,
		"data:image/svg+xml;charset=UTF-8," + strings.ReplaceAll(esc, "%20", " "),
	} {
		out, ok := DecodeDataURIImage(u, 40, 0, cc)
		if !ok {
			t.Fatalf("svg url failed: %.60s", u)
		}
		if img := decodePNG(t, out); img.Bounds().Dx() != 40 || img.Bounds().Dy() != 20 {
			t.Fatalf("dims %v", img.Bounds())
		}
	}
	// PNG
	p := encPNG(t)
	if out, ok := DecodeDataURIImage("data:image/png;base64,"+base64.StdEncoding.EncodeToString(p), 0, 0, cc); !ok || !bytes.Equal(out, p) {
		t.Fatal("png")
	}
	// JPEG
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil)
	for _, m := range []string{"jpeg", "jpg"} {
		if out, ok := DecodeDataURIImage("data:image/"+m+";base64,"+base64.StdEncoding.EncodeToString(jb.Bytes()), 0, 0, cc); !ok || !bytes.Equal(out, jb.Bytes()) {
			t.Fatal(m)
		}
	}
	// GIF
	var gb bytes.Buffer
	_ = gif.Encode(&gb, image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White}), nil)
	if out, ok := DecodeDataURIImage("data:image/gif;base64,"+base64.StdEncoding.EncodeToString(gb.Bytes()), 0, 0, cc); !ok || !bytes.Equal(out, gb.Bytes()) {
		t.Fatal("gif")
	}
	// WebP: minimal valid 1x1 lossless
	webp, _ := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if out, ok := DecodeDataURIImage("data:image/webp;base64,"+base64.StdEncoding.EncodeToString(webp), 0, 0, cc); !ok || !bytes.Equal(out, webp) {
		t.Fatal("webp")
	}
}

func TestDataURIInvalid(t *testing.T) {
	p := base64.StdEncoding.EncodeToString(encPNG(t))
	bad := []string{
		"", "http://example.com/a.png", "data:", "data:image/png;base64", "data:text/html;base64,PGI+",
		"data:image/png;base64,!!!notbase64!!!", "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("not a png")),
		"data:image/bmp;base64," + p, "data:image/png," + p,
		"data:image/svg+xml;base64,", "data:image/svg+xml," + `<svg><image href="file:///etc/passwd"/></svg>`,
		"data:image/svg+xml,%3C!DOCTYPE%20svg%20%5B%3C!ENTITY%20a%20%22b%22%3E%5D%3E%3Csvg/%3E",
		"cobalt://foo", "file:///etc/passwd",
	}
	for _, u := range bad {
		if out, ok := DecodeDataURIImage(u, 10, 10, types.Color{}); ok || out != nil {
			t.Errorf("expected failure for %.60q", u)
		}
	}
	// caps
	huge := "data:image/svg+xml;base64," + strings.Repeat("A", 3*1024*1024+1)
	if _, ok := DecodeDataURIImage(huge, 1, 1, types.Color{}); ok {
		t.Error("uri cap")
	}
	payload := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), 2*1024*1024+10))
	if _, ok := DecodeDataURIImage("data:image/png;base64,"+payload, 1, 1, types.Color{}); ok {
		t.Error("payload cap")
	}
}
