// Package media implements Cobalt's secure native media player launcher.
package media

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"sync"

	"github.com/cinderflaer/cobalt/internal/config"
)

const (
	maxURLLen     = 4096
	maxTitleRunes = 200
	defaultTitle  = "Cobalt Video"
	defaultPlayer = "mpv"
)

// ErrPlayerDisabled is returned when the external player is disabled in config.
var ErrPlayerDisabled = errors.New("media: external player is disabled (media.enable_external_player=false)")

// ValidateMediaURL strictly accepts only http(s) URLs with a hostname and
// rejects anything that could be interpreted as an option or contains control chars.
func ValidateMediaURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("media: empty URL")
	}
	if len(rawURL) > maxURLLen {
		return fmt.Errorf("media: URL too long (%d > %d bytes)", len(rawURL), maxURLLen)
	}
	if rawURL[0] == '-' {
		return errors.New("media: URL must not start with '-'")
	}
	for i := 0; i < len(rawURL); i++ {
		c := rawURL[i]
		if c <= 0x20 || c == 0x7f {
			return errors.New("media: URL contains control character or whitespace")
		}
	}
	if strings.TrimSpace(rawURL) != rawURL {
		return errors.New("media: URL has leading or trailing whitespace")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("media: invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("media: unsupported URL scheme %q (only http/https)", u.Scheme)
	}
	if u.Hostname() == "" {
		return errors.New("media: URL has no host")
	}
	return nil
}

func validatePlayerCommand(cmd string) error {
	if cmd == "" {
		return errors.New("media: empty player command")
	}
	if cmd[0] == '-' {
		return fmt.Errorf("media: unsafe player command %q: leading '-'", cmd)
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '.', c == '_', c == '/', c == '-':
		default:
			return fmt.Errorf("media: unsafe player command %q: disallowed character %q", cmd, c)
		}
	}
	return nil
}

func sanitizeTitle(title string) string {
	var b strings.Builder
	for _, r := range title {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	t := strings.TrimSpace(b.String())
	if r := []rune(t); len(r) > maxTitleRunes {
		t = strings.TrimSpace(string(r[:maxTitleRunes]))
	}
	if t == "" {
		return defaultTitle
	}
	return t
}

// proc is a spawned player process.
type proc interface {
	Wait() error
	Kill() error
}

type execProc struct{ cmd *exec.Cmd }

func (p execProc) Wait() error { return p.cmd.Wait() }
func (p execProc) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func execStart(bin string, args []string) (proc, error) {
	cmd := exec.Command(bin, args...) // no shell; not tied to any ctx
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return execProc{cmd}, nil
}

type active struct {
	p    proc
	done chan struct{}
}

// Player launches external native media players.
type Player struct {
	cfg      config.MediaConfig
	lookPath func(string) (string, error)
	start    func(bin string, args []string) (proc, error)

	mu     sync.Mutex
	procs  map[*active]struct{}
	closed bool
}

// NewPlayer creates a Player from cfg.
func NewPlayer(cfg config.MediaConfig) *Player {
	return &Player{
		cfg:      cfg,
		lookPath: exec.LookPath,
		start:    execStart,
		procs:    make(map[*active]struct{}),
	}
}

// Play launches the external player for rawURL without blocking.
func (p *Player) Play(ctx context.Context, rawURL string, title string) error {
	if err := ValidateMediaURL(rawURL); err != nil {
		return err
	}
	if !p.cfg.EnableExternalPlayer {
		return ErrPlayerDisabled
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	name := p.cfg.PlayerCommand
	if name == "" {
		name = defaultPlayer
	}
	if err := validatePlayerCommand(name); err != nil {
		return err
	}
	bin, err := p.lookPath(name)
	if err != nil {
		return fmt.Errorf("media: player %q not found in PATH (install it, e.g. mpv + yt-dlp): %w", name, err)
	}
	args := []string{"--force-window=immediate", "--ytdl=yes", "--title=" + sanitizeTitle(title), "--", rawURL}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("media: player is closed")
	}
	pr, err := p.start(bin, args)
	if err != nil {
		return fmt.Errorf("media: failed to start %q: %w", bin, err)
	}
	a := &active{p: pr, done: make(chan struct{})}
	p.procs[a] = struct{}{}
	go func() {
		_ = pr.Wait()
		p.mu.Lock()
		delete(p.procs, a)
		p.mu.Unlock()
		close(a.done)
	}()
	return nil
}

// Close terminates all active players and waits for them to be reaped.
// Safe to call multiple times.
func (p *Player) Close() error {
	p.mu.Lock()
	p.closed = true
	list := make([]*active, 0, len(p.procs))
	for a := range p.procs {
		list = append(list, a)
	}
	p.mu.Unlock()
	for _, a := range list {
		_ = a.p.Kill()
	}
	for _, a := range list {
		<-a.done
	}
	return nil
}
