package ui

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"sync"
	"time"

	"gioui.org/op/paint"
	"github.com/cinderflaer/cobalt/internal/types"
	_ "golang.org/x/image/webp"
)

const maxCachedImages = 128

type cachedImage struct {
	op   paint.ImageOp
	size image.Point
}

// ImageCache is a thread-safe bounded cache of decoded images.
type ImageCache struct {
	mu       sync.Mutex
	net      types.NetClient
	onReady  func()
	items    map[string]cachedImage
	order    []string
	inflight map[string]bool
	failed   map[string]bool
}

// NewImageCache creates an image cache; onReady is invoked after async loads complete.
func NewImageCache(netClient types.NetClient, onReady func()) *ImageCache {
	return &ImageCache{
		net:      netClient,
		onReady:  onReady,
		items:    map[string]cachedImage{},
		inflight: map[string]bool{},
		failed:   map[string]bool{},
	}
}

func (c *ImageCache) store(key string, ci cachedImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; !ok {
		c.order = append(c.order, key)
		for len(c.order) > maxCachedImages {
			delete(c.items, c.order[0])
			c.order = c.order[1:]
		}
	}
	c.items[key] = ci
}

func (c *ImageCache) lookup(key string) (cachedImage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ci, ok := c.items[key]
	return ci, ok
}

// DecodeBytes decodes (or returns the cached) image for key.
func (c *ImageCache) DecodeBytes(key string, data []byte) (paint.ImageOp, image.Point, bool) {
	if ci, ok := c.lookup(key); ok {
		return ci.op, ci.size, true
	}
	c.mu.Lock()
	bad := c.failed[key]
	c.mu.Unlock()
	if bad || len(data) == 0 {
		return paint.ImageOp{}, image.Point{}, false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		c.mu.Lock()
		c.failed[key] = true
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	ci := cachedImage{op: paint.NewImageOp(img), size: img.Bounds().Size()}
	c.store(key, ci)
	return ci.op, ci.size, true
}

// GetOrFetch returns a cached image or starts an async fetch.
func (c *ImageCache) GetOrFetch(ctx context.Context, imgURL string) (paint.ImageOp, image.Point, bool) {
	if ci, ok := c.lookup(imgURL); ok {
		return ci.op, ci.size, true
	}
	c.mu.Lock()
	if imgURL == "" || c.net == nil || c.inflight[imgURL] || c.failed[imgURL] {
		c.mu.Unlock()
		return paint.ImageOp{}, image.Point{}, false
	}
	c.inflight[imgURL] = true
	c.mu.Unlock()

	go func() {
		ok := false
		defer func() {
			c.mu.Lock()
			delete(c.inflight, imgURL)
			if !ok {
				c.failed[imgURL] = true
			}
			c.mu.Unlock()
			if c.onReady != nil {
				c.onReady()
			}
		}()
		if ctx == nil {
			ctx = context.Background()
		}
		fctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		resp, err := c.net.Fetch(fctx, &types.FetchRequest{
			URL:           imgURL,
			Method:        "GET",
			Accept:        "image/avif,image/webp,image/png,image/jpeg,image/*;q=0.8,*/*;q=0.5",
			IsSubresource: true,
			Timeout:       8 * time.Second,
		})
		if err != nil || resp == nil || len(resp.Body) == 0 {
			return
		}
		img, _, err := image.Decode(bytes.NewReader(resp.Body))
		if err != nil {
			return
		}
		c.store(imgURL, cachedImage{op: paint.NewImageOp(img), size: img.Bounds().Size()})
		ok = true
	}()
	return paint.ImageOp{}, image.Point{}, false
}

// Clear drops all cached images and failure records.
func (c *ImageCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string]cachedImage{}
	c.order = nil
	c.failed = map[string]bool{}
}
