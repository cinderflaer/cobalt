package net

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// MaxDecodedSize caps decompressed payloads (zip-bomb guard).
const MaxDecodedSize = 64 << 20

// maxEncodingLayers caps nested Content-Encoding chains against layered decompression bombs.
const maxEncodingLayers = 5

// ErrTooLarge is returned when a decoded body exceeds MaxDecodedSize.
var ErrTooLarge = errors.New("net: decoded body exceeds 64MB limit")

var zstdPool = sync.Pool{New: func() any {
	d, _ := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxDecodedSize))
	return d
}}

// Decompress decodes body according to a Content-Encoding value (possibly a
// comma-separated chain, applied in reverse order). Unknown encodings error.
func Decompress(body []byte, contentEncoding string) ([]byte, error) {
	if strings.TrimSpace(contentEncoding) == "" {
		return body, nil
	}
	encs := strings.Split(contentEncoding, ",")
	layers := 0
	for i := len(encs) - 1; i >= 0; i-- {
		enc := strings.ToLower(strings.TrimSpace(encs[i]))
		if enc == "" || enc == "identity" {
			continue
		}
		layers++
		if layers > maxEncodingLayers {
			return nil, fmt.Errorf("net: too many content-encoding layers (max %d)", maxEncodingLayers)
		}
		var err error
		switch enc {
		case "gzip", "x-gzip":
			body, err = decodeReader(body, func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) })
		case "deflate":
			body, err = decodeDeflate(body)
		case "br":
			body, err = decodeReader(body, func(r io.Reader) (io.Reader, error) { return brotli.NewReader(r), nil })
		case "zstd":
			body, err = decodeZstd(body)
		default:
			return nil, fmt.Errorf("net: unsupported content-encoding %q", enc)
		}
		if err != nil {
			return nil, fmt.Errorf("net: decode %s: %w", enc, err)
		}
	}
	return body, nil
}

func readCapped(r io.Reader) ([]byte, error) {
	out, err := io.ReadAll(io.LimitReader(r, MaxDecodedSize+1))
	if err != nil {
		return nil, err
	}
	if len(out) > MaxDecodedSize {
		return nil, ErrTooLarge
	}
	return out, nil
}

func decodeReader(body []byte, mk func(io.Reader) (io.Reader, error)) ([]byte, error) {
	r, err := mk(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if c, ok := r.(io.Closer); ok {
		defer c.Close()
	}
	return readCapped(r)
}

func decodeDeflate(body []byte) ([]byte, error) {
	out, err := decodeReader(body, func(r io.Reader) (io.Reader, error) { return zlib.NewReader(r) })
	if err == nil || errors.Is(err, ErrTooLarge) {
		return out, err
	}
	return decodeReader(body, func(r io.Reader) (io.Reader, error) { return flate.NewReader(r), nil })
}

func decodeZstd(body []byte) ([]byte, error) {
	d := zstdPool.Get().(*zstd.Decoder)
	defer zstdPool.Put(d)
	out, err := d.DecodeAll(body, nil)
	if err != nil {
		if errors.Is(err, zstd.ErrDecoderSizeExceeded) {
			return nil, ErrTooLarge
		}
		return nil, err
	}
	if len(out) > MaxDecodedSize {
		return nil, ErrTooLarge
	}
	return out, nil
}
