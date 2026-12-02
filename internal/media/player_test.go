package media

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cinderflaer/cobalt/internal/config"
)

type fakeProc struct {
	done   chan struct{}
	once   sync.Once
	killed bool
	mu     sync.Mutex
}

func newFake() *fakeProc        { return &fakeProc{done: make(chan struct{})} }
func (f *fakeProc) Wait() error { <-f.done; return nil }
func (f *fakeProc) Kill() error {
	f.mu.Lock()
	f.killed = true
	f.mu.Unlock()
	f.once.Do(func() { close(f.done) })
	return nil
}

type harness struct {
	p       *Player
	mu      sync.Mutex
	lookups []string
	starts  [][]string
	bins    []string
	procs   []*fakeProc
}

func newHarness(cfg config.MediaConfig) *harness {
	h := &harness{}
	h.p = NewPlayer(cfg)
	h.p.lookPath = func(n string) (string, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.lookups = append(h.lookups, n)
		return "/usr/bin/" + n, nil
	}
	h.p.start = func(bin string, args []string) (proc, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		f := newFake()
		h.bins = append(h.bins, bin)
		h.starts = append(h.starts, args)
		h.procs = append(h.procs, f)
		return f, nil
	}
	return h
}

func enabled() config.MediaConfig {
	return config.MediaConfig{PlayerCommand: "mpv", EnableExternalPlayer: true}
}

func TestPlayArgv(t *testing.T) {
	h := newHarness(enabled())
	defer h.p.Close()
	u := "https://example.com/watch?v=1#t=2"
	if err := h.p.Play(context.Background(), u, "  My\nVideo\x00 "); err != nil {
		t.Fatal(err)
	}
	want := []string{"--force-window=immediate", "--ytdl=yes", "--title=MyVideo", "--", u}
	if !reflect.DeepEqual(h.starts[0], want) {
		t.Fatalf("argv = %q, want %q", h.starts[0], want)
	}
	if h.bins[0] != "/usr/bin/mpv" {
		t.Fatalf("bin = %q", h.bins[0])
	}
	n := len(h.starts[0])
	if h.starts[0][n-2] != "--" || h.starts[0][n-1] != u {
		t.Fatal("-- must immediately precede URL")
	}
}

func TestDefaultCommandAndTitle(t *testing.T) {
	h := newHarness(config.MediaConfig{EnableExternalPlayer: true})
	defer h.p.Close()
	if err := h.p.Play(nil, "http://a.b/", " \n "); err != nil {
		t.Fatal(err)
	}
	if h.lookups[0] != "mpv" {
		t.Fatalf("lookup %q", h.lookups[0])
	}
	if h.starts[0][2] != "--title=Cobalt Video" {
		t.Fatalf("title arg %q", h.starts[0][2])
	}
}

func TestTitleCap(t *testing.T) {
	got := sanitizeTitle(strings.Repeat("é", 500))
	if len([]rune(got)) != maxTitleRunes {
		t.Fatalf("len %d", len([]rune(got)))
	}
}

func TestValidateMediaURL(t *testing.T) {
	good := []string{
		"http://example.com", "https://example.com/a?b=c#d", "https://example.com:8443/x",
		"http://[::1]:8080/v", "https://[2001:db8::1]/", "https://youtu.be/abc",
	}
	for _, s := range good {
		if err := ValidateMediaURL(s); err != nil {
			t.Errorf("%q rejected: %v", s, err)
		}
	}
	bad := []string{
		"", "file:///etc/passwd", "cobalt://home", "javascript:alert(1)", "data:text/html,x",
		"ftp://example.com/x", "http://", "https://", "http:///path", "-v", "--script=/tmp/x.lua",
		"https://a.b/\n", "https://a.b/\r", "https://a.b/\x00", "https://a.b/\t", "https://a.b/\x7f",
		"https://a.b/x y", " https://a.b/", "https://a.b/ ", "example.com", "//example.com",
		"https://a.b/" + strings.Repeat("a", 4097),
	}
	for _, s := range bad {
		if err := ValidateMediaURL(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
	if err := ValidateMediaURL("https://a.b/" + strings.Repeat("a", 4096-12)); err != nil {
		t.Errorf("exactly 4096 rejected: %v", err)
	}
}

func TestPlayRejectsBadURLWithoutLaunch(t *testing.T) {
	h := newHarness(enabled())
	if err := h.p.Play(context.Background(), "--script=/tmp/x.lua", "t"); err == nil {
		t.Fatal("expected error")
	}
	if len(h.lookups)+len(h.starts) != 0 {
		t.Fatal("launched")
	}
}

func TestDisabled(t *testing.T) {
	h := newHarness(config.MediaConfig{PlayerCommand: "mpv"})
	err := h.p.Play(context.Background(), "https://a.b/", "t")
	if !errors.Is(err, ErrPlayerDisabled) {
		t.Fatalf("err = %v", err)
	}
	if len(h.lookups)+len(h.starts) != 0 {
		t.Fatal("lookPath/runner invoked")
	}
}

func TestMissingBinary(t *testing.T) {
	h := newHarness(enabled())
	h.p.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	err := h.p.Play(context.Background(), "https://a.b/", "t")
	if err == nil || !strings.Contains(err.Error(), `"mpv" not found`) {
		t.Fatalf("err = %v", err)
	}
	if len(h.starts) != 0 {
		t.Fatal("started")
	}
}

func TestUnsafeCommand(t *testing.T) {
	for _, c := range []string{"-mpv", "--x", "mpv;ls", "a|b", "a&b", "$HOME/mpv", "`id`", "a(b)", "a<b", "a>b", "a'b", `a"b`, "a*", "a?", "mpv x", "mpv\n", "mpv\r", "mpv\t", "mpv\x00", " mpv"} {
		h := newHarness(config.MediaConfig{PlayerCommand: c, EnableExternalPlayer: true})
		if err := h.p.Play(context.Background(), "https://a.b/", "t"); err == nil {
			t.Errorf("%q accepted", c)
		}
		if len(h.lookups)+len(h.starts) != 0 {
			t.Errorf("%q reached lookPath/start", c)
		}
	}
	h := newHarness(config.MediaConfig{PlayerCommand: "/opt/my-player_1.2/mpv", EnableExternalPlayer: true})
	defer h.p.Close()
	if err := h.p.Play(context.Background(), "https://a.b/", "t"); err != nil {
		t.Fatal(err)
	}
}

func TestCancelledCtx(t *testing.T) {
	h := newHarness(enabled())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.p.Play(ctx, "https://a.b/", "t"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(h.lookups)+len(h.starts) != 0 {
		t.Fatal("launched")
	}
}

func (p *Player) activeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.procs)
}

func TestNonBlockingReapAndCtxIndependence(t *testing.T) {
	h := newHarness(enabled())
	defer h.p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := h.p.Play(ctx, "https://a.b/", "t"); err != nil {
		t.Fatal(err)
	}
	cancel() // click ctx ends; process must stay alive
	time.Sleep(20 * time.Millisecond)
	if h.p.activeCount() != 1 {
		t.Fatal("process should still be active after ctx cancel")
	}
	h.procs[0].mu.Lock()
	killed := h.procs[0].killed
	h.procs[0].mu.Unlock()
	if killed {
		t.Fatal("killed by ctx cancel")
	}
	h.procs[0].once.Do(func() { close(h.procs[0].done) }) // natural exit
	deadline := time.Now().Add(2 * time.Second)
	for h.p.activeCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("not reaped")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCloseTerminatesAll(t *testing.T) {
	h := newHarness(enabled())
	for i := 0; i < 3; i++ {
		if err := h.p.Play(context.Background(), "https://a.b/", "t"); err != nil {
			t.Fatal(err)
		}
	}
	if h.p.activeCount() != 3 {
		t.Fatal("want 3 active")
	}
	if err := h.p.Close(); err != nil {
		t.Fatal(err)
	}
	if h.p.activeCount() != 0 {
		t.Fatal("still active")
	}
	for i, f := range h.procs {
		f.mu.Lock()
		k := f.killed
		f.mu.Unlock()
		if !k {
			t.Errorf("proc %d not killed", i)
		}
	}
	if err := h.p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.p.Play(context.Background(), "https://a.b/", "t"); err == nil {
		t.Fatal("play after close should fail")
	}
}

func TestConcurrentPlayClose(t *testing.T) {
	h := newHarness(enabled())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = h.p.Play(context.Background(), "https://a.b/", "t") }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); _ = h.p.Close() }()
	wg.Wait()
	_ = h.p.Close()
	if h.p.activeCount() != 0 {
		t.Fatal("leak")
	}
}
