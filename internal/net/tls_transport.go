package net

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"

	"github.com/cinderflaer/cobalt/internal/config"
)

// ResolveTLSProfile maps a config profile name to a utls ClientHelloID.
func ResolveTLSProfile(name string) utls.ClientHelloID {
	n := strings.ToLower(strings.TrimPrefix(strings.ToLower(name), "firefox_"))
	switch n {
	case "55":
		return utls.HelloFirefox_55
	case "56":
		return utls.HelloFirefox_56
	case "63":
		return utls.HelloFirefox_63
	case "65":
		return utls.HelloFirefox_65
	case "99":
		return utls.HelloFirefox_99
	case "102":
		return utls.HelloFirefox_102
	case "105":
		return utls.HelloFirefox_105
	case "120":
		return utls.HelloFirefox_120
	}
	return utls.HelloFirefox_Auto // "auto", "133", unknown → newest preset available
}

// TransportOptions configures a FirefoxTransport.
type TransportOptions struct {
	RootCAs             *x509.CertPool
	DNS                 *DNSCache
	MaxIdleConnsPerHost int
}

type hostEntry struct {
	mu    sync.Mutex
	proto string // "", "h2", "http/1.1"
	h2    *http2.ClientConn
}

// FirefoxTransport is an http.RoundTripper that presents a Firefox TLS
// fingerprint via uTLS and pools persistent HTTP/2 and HTTP/1.1 connections.
// Compression is never negotiated automatically; callers decode bodies.
type FirefoxTransport struct {
	helloID  utls.ClientHelloID
	rootCAs  *x509.CertPool
	sessions utls.ClientSessionCache
	dns      *DNSCache
	h1       *http.Transport
	h2t      *http2.Transport

	mu      sync.Mutex
	hosts   map[string]*hostEntry
	pending map[string][]net.Conn // pre-dialed http/1.1 conns awaiting h1 pool
}

// NewFirefoxTransport builds a transport for cfg.
func NewFirefoxTransport(cfg *config.Config, o TransportOptions) *FirefoxTransport {
	if o.DNS == nil {
		o.DNS = NewDNSCache(DefaultDNSTTL, 1024)
	}
	if o.MaxIdleConnsPerHost <= 0 {
		o.MaxIdleConnsPerHost = 16
	}
	t := &FirefoxTransport{
		helloID:  ResolveTLSProfile(cfg.Firefox.TLSProfile),
		rootCAs:  o.RootCAs,
		sessions: utls.NewLRUClientSessionCache(256),
		dns:      o.DNS,
		hosts:    map[string]*hostEntry{},
		pending:  map[string][]net.Conn{},
		h2t:      &http2.Transport{DisableCompression: true},
	}
	t.h1 = &http.Transport{
		DialContext:         o.DNS.DialContext,
		DialTLSContext:      t.dialH1TLS,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: o.MaxIdleConnsPerHost,
		IdleConnTimeout:     90 * time.Second,
	}
	return t
}

// DNS exposes the underlying DNS cache.
func (t *FirefoxTransport) DNS() *DNSCache { return t.dns }

func (t *FirefoxTransport) entry(addr string) *hostEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.hosts[addr]
	if e == nil {
		e = &hostEntry{}
		t.hosts[addr] = e
	}
	return e
}

// dialTLS dials addr and performs a uTLS handshake. h1Only strips h2 from ALPN.
func (t *FirefoxTransport) dialTLS(ctx context.Context, addr string, h1Only bool) (*utls.UConn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	raw, err := t.dns.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	tlsCfg := &utls.Config{
		ServerName:         host,
		RootCAs:            t.rootCAs,
		ClientSessionCache: t.sessions,
		// Firefox uTLS presets omit PreSharedKeyExtension. Predefined ClientHelloIDs
		// default to skipping TLS 1.3 resumption when PSK is absent, but HelloCustom
		// (used when rewriting ALPN for h1Only) panics in initPskExt unless enabled.
		PreferSkipResumptionOnNilExtension: true,
	}
	var uc *utls.UConn
	if h1Only {
		spec, err := utls.UTLSIdToSpec(t.helloID)
		if err != nil {
			raw.Close()
			return nil, err
		}
		for _, ext := range spec.Extensions {
			if a, ok := ext.(*utls.ALPNExtension); ok {
				a.AlpnProtocols = []string{"http/1.1"}
			}
		}
		uc = utls.UClient(raw, tlsCfg, utls.HelloCustom)
		if err := uc.ApplyPreset(&spec); err != nil {
			raw.Close()
			return nil, err
		}
	} else {
		uc = utls.UClient(raw, tlsCfg, t.helloID)
	}
	start := time.Now()
	err = uc.HandshakeContext(ctx)
	if tm := TimingsFrom(ctx); tm != nil {
		tm.AddTLS(time.Since(start))
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	return uc, nil
}

func (t *FirefoxTransport) dialH1TLS(ctx context.Context, network, addr string) (net.Conn, error) {
	t.mu.Lock()
	if q := t.pending[addr]; len(q) > 0 {
		c := q[0]
		t.pending[addr] = q[1:]
		t.mu.Unlock()
		return c, nil
	}
	t.mu.Unlock()
	return t.dialTLS(ctx, addr, true)
}

func canonAddr(u interface {
	Hostname() string
	Port() string
}, scheme string) string {
	p := u.Port()
	if p == "" {
		p = "80"
		if scheme == "https" {
			p = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), p)
}

// RoundTrip implements http.RoundTripper.
func (t *FirefoxTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.roundTrip(req)
	if err == nil {
		if tm := TimingsFrom(req.Context()); tm != nil {
			tm.SetTTFB(time.Since(start))
		}
	}
	return resp, err
}

func (t *FirefoxTransport) roundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return t.h1.RoundTrip(req)
	}
	addr := canonAddr(req.URL, "https")
	e := t.entry(addr)
	for attempt := 0; ; attempt++ {
		e.mu.Lock()
		switch e.proto {
		case "http/1.1":
			e.mu.Unlock()
			return t.h1.RoundTrip(req)
		case "h2":
			if cc := e.h2; cc != nil && cc.CanTakeNewRequest() {
				e.mu.Unlock()
				resp, err := cc.RoundTrip(req)
				if err != nil && attempt == 0 && !cc.CanTakeNewRequest() && retryable(req) && req.Context().Err() == nil {
					continue
				}
				return resp, err
			}
		}
		// need a fresh connection
		uc, err := t.dialTLS(req.Context(), addr, false)
		if err != nil {
			e.mu.Unlock()
			return nil, err
		}
		if uc.ConnectionState().NegotiatedProtocol == "h2" {
			cc, err := t.h2t.NewClientConn(uc)
			if err != nil {
				e.mu.Unlock()
				uc.Close()
				return nil, err
			}
			e.proto, e.h2 = "h2", cc
			e.mu.Unlock()
			return cc.RoundTrip(req)
		}
		e.proto = "http/1.1"
		t.mu.Lock()
		t.pending[addr] = append(t.pending[addr], uc)
		t.mu.Unlock()
		e.mu.Unlock()
		return t.h1.RoundTrip(req)
	}
}

func retryable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// CloseIdleConnections closes idle pooled connections.
func (t *FirefoxTransport) CloseIdleConnections() {
	t.h1.CloseIdleConnections()
	t.mu.Lock()
	hosts := make([]*hostEntry, 0, len(t.hosts))
	for _, e := range t.hosts {
		hosts = append(hosts, e)
	}
	t.mu.Unlock()
	for _, e := range hosts {
		e.mu.Lock()
		if e.h2 != nil && e.h2.State().StreamsActive == 0 {
			e.h2.Close()
			e.h2, e.proto = nil, ""
		}
		e.mu.Unlock()
	}
}

// Close closes all connections, including active ones.
func (t *FirefoxTransport) Close() error {
	t.h1.CloseIdleConnections()
	t.mu.Lock()
	defer t.mu.Unlock()
	var errs []error
	for _, e := range t.hosts {
		e.mu.Lock()
		if e.h2 != nil {
			errs = append(errs, e.h2.Close())
			e.h2 = nil
		}
		e.mu.Unlock()
	}
	for k, q := range t.pending {
		for _, c := range q {
			c.Close()
		}
		delete(t.pending, k)
	}
	return errors.Join(errs...)
}
