package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/mod"
	cnet "github.com/cinderflaer/cobalt/internal/net"
	"github.com/cinderflaer/cobalt/internal/poison"
	"github.com/cinderflaer/cobalt/internal/types"
)

const (
	defaultStreamBufSize   = 32 * 1024
	connectHandshakeTimeout = 10 * time.Second
	wsDialTimeout          = 15 * time.Second
)

// Stats holds live atomic counters exported by Server.Stats().
type Stats struct {
	RequestsTotal          uint64 `json:"requests_total"`
	RequestsForwarded      uint64 `json:"requests_forwarded"`
	RequestsBlocked        uint64 `json:"requests_blocked"`
	TrackersShortCircuited uint64 `json:"trackers_short_circuited"`
	LinksUnwrapped         uint64 `json:"links_unwrapped"`
	RequestsRejected       uint64 `json:"requests_rejected"`
	ConnectTunnels         uint64 `json:"connect_tunnels"`
	WebSocketTunnels       uint64 `json:"websocket_tunnels"`
	BytesStreamed          uint64 `json:"bytes_streamed"`
}

type options struct {
	cfg              *config.Config
	upstreamRootCAs  *x509.CertPool
	transport        http.RoundTripper
	allowLoopback    bool
	allowLoopbackSet bool
	allowPrivate     bool
	certCacheSize    int
	allowedPorts     map[int]struct{}
}

// Option configures a proxy Server.
type Option func(*options)

// WithConfig overrides the default Cobalt configuration used for Firefox identity
// and transport defaults.
func WithConfig(cfg *config.Config) Option {
	return func(o *options) { o.cfg = cfg }
}

// WithUpstreamRootCAs injects a custom root CA pool for verifying upstream TLS
// servers (intended for deterministic offline tests with httptest.NewTLSServer).
// Unless WithAllowLoopbackTargets(false) is also specified, setting a non-nil
// upstream root CA pool permits forwarding to loopback targets.
func WithUpstreamRootCAs(pool *x509.CertPool) Option {
	return func(o *options) { o.upstreamRootCAs = pool }
}

// WithUpstreamTransport overrides the upstream http.RoundTripper (defaults to
// internal/net.NewFirefoxTransport).
func WithUpstreamTransport(rt http.RoundTripper) Option {
	return func(o *options) { o.transport = rt }
}

// WithAllowLoopbackTargets controls whether the proxy allows forwarding/CONNECT
// to loopback targets (127.0.0.1, ::1, localhost). Self-proxy connections to the
// proxy's own listening port are always rejected.
func WithAllowLoopbackTargets(allow bool) Option {
	return func(o *options) {
		o.allowLoopback = allow
		o.allowLoopbackSet = true
	}
}

// WithAllowPrivateTargets controls whether the proxy allows forwarding/CONNECT
// to RFC1918/link-local private network targets. Defaults to false.
func WithAllowPrivateTargets(allow bool) Option {
	return func(o *options) { o.allowPrivate = allow }
}

// WithCertCacheSize sets the bounded LRU leaf certificate cache capacity.
func WithCertCacheSize(n int) Option {
	return func(o *options) { o.certCacheSize = n }
}

// WithAllowedConnectPorts restricts HTTP CONNECT tunneling strictly to the
// specified port numbers (in addition to blocking unsafe ports).
func WithAllowedConnectPorts(ports ...int) Option {
	return func(o *options) {
		o.allowedPorts = make(map[int]struct{}, len(ports))
		for _, p := range ports {
			o.allowedPorts[p] = struct{}{}
		}
	}
}

type ctxKey int

const ctxKeyConnectAuthority ctxKey = 1

// mitmConn wraps a server-side *tls.Conn established inside CONNECT so the MITM
// HTTP server knows the original CONNECT authority.
type mitmConn struct {
	*tls.Conn
	connectAuthority string
}

// bufferedConn ensures any bytes already buffered by bufio.Reader before
// hijacking are read before reading from the underlying net.Conn.
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// chanListener feeds handshaked MITM TLS connections into a single shared
// *http.Server without spawning a server per CONNECT tunnel.
type chanListener struct {
	addr      net.Addr
	conns     chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{
		addr:  addr,
		conns: make(chan net.Conn, 64),
		done:  make(chan struct{}),
	}
}

func (l *chanListener) push(c net.Conn) bool {
	select {
	case <-l.done:
		_ = c.Close()
		return false
	default:
	}
	select {
	case l.conns <- c:
		return true
	case <-l.done:
		_ = c.Close()
		return false
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.done)
		for {
			select {
			case c := <-l.conns:
				_ = c.Close()
			default:
				return
			}
		}
	})
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

// Server is Cobalt's loopback-only HTTP + HTTPS CONNECT MITM privacy proxy.
type Server struct {
	ca              *CA
	netClient       types.NetClient
	mods            types.ModManager
	cfg             *config.Config
	identity        types.FirefoxIdentity
	transport       http.RoundTripper
	ownedFT         *cnet.FirefoxTransport
	upstreamRootCAs *x509.CertPool
	policy          targetPolicy

	ln           net.Listener
	addr         string
	httpServer   *http.Server
	mitmListener *chanListener
	mitmServer   *http.Server

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once

	bufPool sync.Pool

	requestsTotal          atomic.Uint64
	requestsForwarded      atomic.Uint64
	requestsBlocked        atomic.Uint64
	trackersShortCircuited atomic.Uint64
	linksUnwrapped         atomic.Uint64
	requestsRejected       atomic.Uint64
	connectTunnels         atomic.Uint64
	webSocketTunnels       atomic.Uint64
	bytesStreamed          atomic.Uint64
}

// New creates and starts a loopback-only MITM proxy Server bound strictly to
// 127.0.0.1:0. Call Close() when finished.
func New(netClient types.NetClient, mods types.ModManager, opts ...Option) (*Server, error) {
	var o options
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}

	cfg := o.cfg
	if cfg == nil {
		cfg = config.Default()
	} else {
		// Copy so we don't mutate caller's config.
		cp := *cfg
		cfg = &cp
	}

	id := cfg.Firefox.ToIdentity()
	if netClient != nil {
		nid := netClient.Identity()
		if nid.UserAgent != "" {
			id.UserAgent = nid.UserAgent
		}
		if nid.AcceptLanguage != "" {
			id.AcceptLanguage = nid.AcceptLanguage
		}
		if nid.AcceptEncoding != "" {
			id.AcceptEncoding = nid.AcceptEncoding
		}
		if nid.TLSProfile != "" {
			id.TLSProfile = nid.TLSProfile
			cfg.Firefox.TLSProfile = nid.TLSProfile
		}
		id.DoNotTrack = nid.DoNotTrack
		id.SecGPC = nid.SecGPC
	}
	if id.UserAgent == "" {
		id.UserAgent = config.DefaultFirefoxUA
	}
	if id.AcceptLanguage == "" {
		id.AcceptLanguage = config.DefaultFirefoxAcceptLanguage
	}

	ca, err := NewCA(o.certCacheSize)
	if err != nil {
		return nil, err
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("proxy: listen 127.0.0.1:0: %w", err)
	}
	tcpAddr, ok := rawLn.Addr().(*net.TCPAddr)
	if !ok {
		_ = rawLn.Close()
		return nil, errors.New("proxy: unexpected listener address type")
	}
	ln := &loopbackListener{Listener: rawLn}

	allowLoopback := o.allowLoopback
	if !o.allowLoopbackSet && o.upstreamRootCAs != nil {
		allowLoopback = true
	}

	var ownedFT *cnet.FirefoxTransport
	rt := o.transport
	if rt == nil {
		ownedFT = cnet.NewFirefoxTransport(cfg, cnet.TransportOptions{
			RootCAs:             o.upstreamRootCAs,
			MaxIdleConnsPerHost: cfg.Net.MaxIdleConnsPerHost,
		})
		rt = ownedFT
	}

	ctx, cancel := context.WithCancel(context.Background())

	s := &Server{
		ca:              ca,
		netClient:       netClient,
		mods:            mods,
		cfg:             cfg,
		identity:        id,
		transport:       rt,
		ownedFT:         ownedFT,
		upstreamRootCAs: o.upstreamRootCAs,
		policy: targetPolicy{
			allowLoopback: allowLoopback,
			allowPrivate:  o.allowPrivate,
			allowedPorts:  o.allowedPorts,
			selfPort:      tcpAddr.Port,
		},
		ln:           ln,
		addr:         rawLn.Addr().String(),
		mitmListener: newChanListener(rawLn.Addr()),
		ctx:          ctx,
		cancel:       cancel,
		bufPool: sync.Pool{
			New: func() any {
				b := make([]byte, defaultStreamBufSize)
				return &b
			},
		},
	}

	discardLog := log.New(io.Discard, "", 0)

	s.httpServer = &http.Server{
		Handler:           http.HandlerFunc(s.serveProxy),
		ErrorLog:          discardLog,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return s.ctx },
	}

	s.mitmServer = &http.Server{
		Handler:           http.HandlerFunc(s.serveMITM),
		ErrorLog:          discardLog,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return s.ctx },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if mc, ok := c.(*mitmConn); ok {
				return context.WithValue(ctx, ctxKeyConnectAuthority, mc.connectAuthority)
			}
			return ctx
		},
	}

	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		_ = s.httpServer.Serve(s.ln)
	}()
	go func() {
		defer s.wg.Done()
		_ = s.mitmServer.Serve(s.mitmListener)
	}()

	return s, nil
}

// Addr returns the proxy's loopback listen address (e.g. "127.0.0.1:43210").
func (s *Server) Addr() string { return s.addr }

// ProxyURL returns the full HTTP proxy URL (e.g. "http://127.0.0.1:43210").
func (s *Server) ProxyURL() string { return "http://" + s.addr }

// CACertPEM returns the ephemeral CA certificate in PEM format.
func (s *Server) CACertPEM() []byte { return s.ca.CACertPEM() }

// GetCertificate dynamically mints/fetches a leaf cert for hello.ServerName.
func (s *Server) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	return s.ca.GetCertificate(hello)
}

// CA returns the underlying ephemeral CA instance.
func (s *Server) CA() *CA { return s.ca }

// Stats returns a snapshot of live proxy counters.
func (s *Server) Stats() Stats {
	return Stats{
		RequestsTotal:          s.requestsTotal.Load(),
		RequestsForwarded:      s.requestsForwarded.Load(),
		RequestsBlocked:        s.requestsBlocked.Load(),
		TrackersShortCircuited: s.trackersShortCircuited.Load(),
		LinksUnwrapped:         s.linksUnwrapped.Load(),
		RequestsRejected:       s.requestsRejected.Load(),
		ConnectTunnels:         s.connectTunnels.Load(),
		WebSocketTunnels:       s.webSocketTunnels.Load(),
		BytesStreamed:          s.bytesStreamed.Load(),
	}
}

// Close shuts down the proxy, terminates active tunnels and idle upstream
// connections, and waits for all internal goroutines to exit cleanly.
func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.cancel()
		err = errors.Join(
			s.httpServer.Close(),
			s.mitmListener.Close(),
			s.mitmServer.Close(),
		)
		s.wg.Wait()
		if s.ownedFT != nil {
			err = errors.Join(err, s.ownedFT.Close())
		} else if ci, ok := s.transport.(interface{ CloseIdleConnections() }); ok {
			ci.CloseIdleConnections()
		}
	})
	return err
}

func (s *Server) serveProxy(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAddrString(r.RemoteAddr) {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden: non-loopback client", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodConnect {
		s.handleConnect(w, r)
		return
	}

	// Plain HTTP proxy request must carry an explicit http:// or https:// scheme.
	if r.URL == nil || r.URL.Scheme == "" {
		s.requestsRejected.Add(1)
		http.Error(w, "bad proxy request: missing scheme", http.StatusBadRequest)
		return
	}
	scheme := strings.ToLower(r.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden scheme", http.StatusForbidden)
		return
	}

	targetURL := *r.URL
	targetURL.Scheme = scheme
	if targetURL.Host == "" {
		targetURL.Host = r.Host
	}
	s.handleRequest(w, r, &targetURL)
}

func (s *Server) serveMITM(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAddrString(r.RemoteAddr) {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden: non-loopback client", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodConnect {
		s.requestsRejected.Add(1)
		http.Error(w, "nested CONNECT not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Scheme != "" {
		sc := strings.ToLower(r.URL.Scheme)
		if sc != "http" && sc != "https" {
			s.requestsRejected.Add(1)
			http.Error(w, "forbidden scheme", http.StatusForbidden)
			return
		}
	}

	connectAuthority, _ := r.Context().Value(ctxKeyConnectAuthority).(string)
	targetHost := strings.TrimSpace(r.Host)
	if targetHost == "" {
		targetHost = connectAuthority
	} else if connectAuthority != "" {
		// Preserve non-default CONNECT port if Host header omitted it.
		if _, _, err := net.SplitHostPort(targetHost); err != nil {
			if cHost, cPort, err2 := net.SplitHostPort(connectAuthority); err2 == nil && cPort != "443" {
				if strings.EqualFold(strings.Trim(targetHost, "[]"), cHost) {
					targetHost = connectAuthority
				}
			}
		}
	}

	targetURL := *r.URL
	targetURL.Scheme = "https"
	targetURL.Host = targetHost
	s.handleRequest(w, r, &targetURL)
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	authority := strings.TrimSpace(r.Host)
	if authority == "" && r.URL != nil {
		authority = strings.TrimSpace(r.URL.Host)
	}
	connectHost, connectPort, err := parseHostPortDefault(authority, "443")
	if err != nil {
		s.requestsRejected.Add(1)
		http.Error(w, "bad CONNECT target", http.StatusBadRequest)
		return
	}
	if err := s.policy.validateHostPort(connectHost, connectPort, true); err != nil {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden CONNECT target: "+err.Error(), http.StatusForbidden)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}

	// Track active handshake in wg so Close() never leaves an orphan goroutine.
	s.wg.Add(1)
	defer s.wg.Done()

	rawConn, brw, err := hj.Hijack()
	if err != nil {
		return
	}

	s.connectTunnels.Add(1)

	_ = rawConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(rawConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = rawConn.Close()
		return
	}
	_ = rawConn.SetWriteDeadline(time.Time{})

	var clientConn net.Conn = rawConn
	if brw != nil && brw.Reader != nil && brw.Reader.Buffered() > 0 {
		clientConn = &bufferedConn{Conn: rawConn, r: brw.Reader}
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := ""
			if hello != nil {
				name = strings.TrimSpace(hello.ServerName)
			}
			if name == "" {
				name = connectHost
			}
			return s.ca.CertForHost(name)
		},
	}

	tlsConn := tls.Server(clientConn, tlsCfg)
	hsCtx, hsCancel := context.WithTimeout(s.ctx, connectHandshakeTimeout)
	err = tlsConn.HandshakeContext(hsCtx)
	hsCancel()
	if err != nil {
		_ = tlsConn.Close()
		return
	}

	mc := &mitmConn{
		Conn:             tlsConn,
		connectAuthority: net.JoinHostPort(connectHost, strconv.Itoa(connectPort)),
	}
	s.mitmListener.push(mc)
}

func (s *Server) handleRequest(w http.ResponseWriter, r *http.Request, targetURL *url.URL) {
	s.requestsTotal.Add(1)

	rawURL := targetURL.String()
	parsedURL, err := validateHTTPURL(rawURL)
	if err != nil {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden URL: "+err.Error(), http.StatusForbidden)
		return
	}
	if err := s.validateURLTarget(parsedURL); err != nil {
		s.requestsRejected.Add(1)
		http.Error(w, "forbidden target: "+err.Error(), http.StatusForbidden)
		return
	}

	resourceType := inferResourceType(r, rawURL)
	referer := r.Header.Get("Referer")

	// 1. Mod request hooks (uBlock Origin, Clean Links & Anti-Relay, custom mods).
	hookCtx := &types.ModHookContext{
		URL:     rawURL,
		Method:  r.Method,
		Headers: cloneHeaders(r.Header),
		Metadata: map[string]string{
			"resource_type": resourceType,
			"page_url":      referer,
		},
	}
	if s.mods != nil {
		_ = s.mods.RunRequestHooks(hookCtx)
	}

	if hookCtx.Cancel {
		s.requestsBlocked.Add(1)
		if synth, ok := mod.GetSyntheticResponse(hookCtx); ok {
			writeSyntheticResponse(w, synth)
			return
		}
		writeBlockedResponse(w, resourceType)
		return
	}

	if hookCtx.URL != "" && hookCtx.URL != rawURL {
		rewritten, err := validateHTTPURL(hookCtx.URL)
		if err != nil {
			s.requestsRejected.Add(1)
			http.Error(w, "forbidden rewritten URL", http.StatusForbidden)
			return
		}
		if isTopLevelNavigation(r, resourceType) {
			s.linksUnwrapped.Add(1)
			w.Header().Set("Location", rewritten.String())
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusFound)
			return
		}
		if err := s.validateURLTarget(rewritten); err != nil {
			s.requestsRejected.Add(1)
			http.Error(w, "forbidden rewritten target", http.StatusForbidden)
			return
		}
		parsedURL = rewritten
		rawURL = rewritten.String()
	}

	// 2. Data Poisoning integration: sub-4us tracker short-circuit + param/referer/cookie hygiene.
	if s.netClient != nil && s.netClient.IsPoisoningEnabled() {
		if isTracker, _ := poison.IsTrackerURL(rawURL); isTracker {
			status, ctype, body := poison.SyntheticTrackerResponse(rawURL)
			s.trackersShortCircuited.Add(1)
			s.requestsBlocked.Add(1)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Cobalt-Poisoned", "short-circuit")
			if ctype != "" {
				w.Header().Set("Content-Type", ctype)
			}
			if len(body) > 0 {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			}
			w.WriteHeader(status)
			if len(body) > 0 && r.Method != http.MethodHead {
				_, _ = w.Write(body)
			}
			return
		}

		if ref := hookCtx.Headers.Get("Referer"); ref != "" {
			if norm, changed := poison.NormalizeReferer(rawURL, ref); changed {
				if norm == "" {
					hookCtx.Headers.Del("Referer")
				} else {
					hookCtx.Headers.Set("Referer", norm)
				}
			}
		}

		if poisonedURL, _, changed := poison.PoisonURLParams(rawURL); changed {
			if pu, err := validateHTTPURL(poisonedURL); err == nil {
				parsedURL = pu
				rawURL = pu.String()
			}
		}

		if ck := hookCtx.Headers.Get("Cookie"); ck != "" {
			if pck, changed := poisonCookieHeader(parsedURL.Hostname(), ck); changed {
				hookCtx.Headers.Set("Cookie", pck)
			}
		}
	}

	// 3. WebSocket upgrade pass-through (ws:// and wss://).
	if isWebSocketUpgrade(r) {
		s.handleWebSocket(w, r, parsedURL, hookCtx.Headers)
		return
	}

	// 4. Streaming upstream forwarding via Firefox 133 TLS + headers.
	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopWatch := context.AfterFunc(s.ctx, cancel)
	defer stopWatch()

	var body io.Reader
	var contentLength int64
	if r.Body != nil && r.Body != http.NoBody && (r.ContentLength != 0 || len(r.TransferEncoding) > 0) {
		body = r.Body
		contentLength = r.ContentLength
	}

	outReq, err := http.NewRequestWithContext(reqCtx, r.Method, rawURL, body)
	if err != nil {
		http.Error(w, "invalid upstream request", http.StatusBadRequest)
		return
	}
	outReq.ContentLength = contentLength
	outReq.Host = parsedURL.Host

	outReq.Header = cloneHeaders(hookCtx.Headers)
	stripHopByHop(outReq.Header)
	stripClientHints(outReq.Header)
	s.applyFirefoxIdentityHeaders(outReq.Header)

	resp, err := s.transport.RoundTrip(outReq)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	s.requestsForwarded.Add(1)

	dstHdr := w.Header()
	copyHeaders(dstHdr, resp.Header)
	stripHopByHop(dstHdr)

	w.WriteHeader(resp.StatusCode)

	if r.Method == http.MethodHead ||
		resp.StatusCode == http.StatusNoContent ||
		resp.StatusCode == http.StatusNotModified ||
		resp.Body == nil {
		return
	}

	n := s.streamCopy(w, resp.Body, shouldFlushStream(resp))
	if n > 0 {
		s.bytesStreamed.Add(uint64(n))
	}
}

func (s *Server) validateURLTarget(u *url.URL) error {
	defPort := "80"
	if strings.EqualFold(u.Scheme, "https") {
		defPort = "443"
	}
	host, port, err := parseHostPortDefault(u.Host, defPort)
	if err != nil {
		return err
	}
	return s.policy.validateHostPort(host, port, false)
}

func (s *Server) applyFirefoxIdentityHeaders(h http.Header) {
	h.Set("User-Agent", s.identity.UserAgent)
	if s.identity.AcceptLanguage != "" {
		h.Set("Accept-Language", s.identity.AcceptLanguage)
	}
	if s.identity.DoNotTrack != "" {
		h.Set("DNT", s.identity.DoNotTrack)
	}
	if s.identity.SecGPC != "" {
		h.Set("Sec-GPC", s.identity.SecGPC)
	}
}

func writeSyntheticResponse(w http.ResponseWriter, synth mod.SyntheticResponse) {
	status := synth.StatusCode
	if status <= 0 {
		status = http.StatusOK
	}
	if synth.Headers != nil {
		copyHeaders(w.Header(), synth.Headers)
		stripHopByHop(w.Header())
	}
	if synth.ContentType != "" {
		w.Header().Set("Content-Type", synth.ContentType)
	}
	body := []byte(synth.Body)
	if len(body) > 0 {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
}

func shouldFlushStream(resp *http.Response) bool {
	if resp.ContentLength < 0 {
		return true
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	return strings.HasPrefix(ct, "text/event-stream")
}

func (s *Server) streamCopy(w http.ResponseWriter, src io.Reader, flush bool) int64 {
	bufPtr := s.bufPool.Get().(*[]byte)
	buf := *bufPtr
	defer s.bufPool.Put(bufPtr)

	if !flush {
		n, _ := io.CopyBuffer(w, src, buf)
		return n
	}

	flusher, _ := w.(http.Flusher)
	var total int64
	for {
		nr, rerr := src.Read(buf)
		if nr > 0 {
			nw, werr := w.Write(buf[:nr])
			if nw > 0 {
				total += int64(nw)
			}
			if flusher != nil {
				flusher.Flush()
			}
			if werr != nil || nw != nr {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	return total
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request, targetURL *url.URL, hookHeaders http.Header) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket hijack unsupported", http.StatusInternalServerError)
		return
	}

	dialCtx, cancel := context.WithTimeout(s.ctx, wsDialTimeout)
	defer cancel()
	stopWatch := context.AfterFunc(r.Context(), cancel)
	defer stopWatch()

	upConn, err := s.dialWebSocketUpstream(dialCtx, targetURL)
	if err != nil {
		http.Error(w, "websocket upstream dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	upReq := r.Clone(dialCtx)
	upReq.RequestURI = ""
	upReq.URL = targetURL
	upReq.Host = targetURL.Host
	upReq.Header = cloneHeaders(hookHeaders)
	// Strip Proxy-* and Client Hints, but preserve Upgrade & Connection: Upgrade.
	for k := range upReq.Header {
		if strings.HasPrefix(strings.ToLower(k), "proxy-") {
			delete(upReq.Header, k)
		}
	}
	stripClientHints(upReq.Header)
	s.applyFirefoxIdentityHeaders(upReq.Header)
	upReq.Header.Set("Connection", "Upgrade")
	upReq.Header.Set("Upgrade", "websocket")

	if err := upReq.Write(upConn); err != nil {
		_ = upConn.Close()
		http.Error(w, "websocket upstream write failed", http.StatusBadGateway)
		return
	}

	upBR := bufio.NewReader(upConn)
	resp, err := http.ReadResponse(upBR, upReq)
	if err != nil {
		_ = upConn.Close()
		http.Error(w, "websocket upstream response failed", http.StatusBadGateway)
		return
	}

	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		defer upConn.Close()
		copyHeaders(w.Header(), resp.Header)
		stripHopByHop(w.Header())
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	s.wg.Add(1)
	defer s.wg.Done()

	clientConn, clientRW, err := hj.Hijack()
	if err != nil {
		_ = resp.Body.Close()
		_ = upConn.Close()
		return
	}
	defer clientConn.Close()
	defer upConn.Close()

	s.webSocketTunnels.Add(1)

	// Write raw HTTP/1.1 101 Switching Protocols response back to client.
	var hdrBuf strings.Builder
	hdrBuf.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	for k, vals := range resp.Header {
		for _, v := range vals {
			hdrBuf.WriteString(k)
			hdrBuf.WriteString(": ")
			hdrBuf.WriteString(v)
			hdrBuf.WriteString("\r\n")
		}
	}
	hdrBuf.WriteString("\r\n")
	if _, err := io.WriteString(clientConn, hdrBuf.String()); err != nil {
		return
	}

	// Ensure Server.Close() unblocks bidirectional io.Copy promptly.
	stopClose := context.AfterFunc(s.ctx, func() {
		_ = clientConn.Close()
		_ = upConn.Close()
	})
	defer stopClose()

	var clientReader io.Reader = clientConn
	if clientRW != nil && clientRW.Reader != nil && clientRW.Reader.Buffered() > 0 {
		clientReader = io.MultiReader(io.LimitReader(clientRW.Reader, int64(clientRW.Reader.Buffered())), clientConn)
	}
	var upReader io.Reader = upConn
	if upBR.Buffered() > 0 {
		upReader = io.MultiReader(io.LimitReader(upBR, int64(upBR.Buffered())), upConn)
	}

	var copyWG sync.WaitGroup
	copyWG.Add(2)
	go func() {
		defer copyWG.Done()
		n, _ := io.Copy(upConn, clientReader)
		if n > 0 {
			s.bytesStreamed.Add(uint64(n))
		}
		closeWrite(upConn)
	}()
	go func() {
		defer copyWG.Done()
		n, _ := io.Copy(clientConn, upReader)
		if n > 0 {
			s.bytesStreamed.Add(uint64(n))
		}
		closeWrite(clientConn)
	}()
	copyWG.Wait()
}

func (s *Server) dialWebSocketUpstream(ctx context.Context, u *url.URL) (net.Conn, error) {
	defPort := "80"
	isTLS := strings.EqualFold(u.Scheme, "https")
	if isTLS {
		defPort = "443"
	}
	host, port, err := parseHostPortDefault(u.Host, defPort)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	var dialer net.Dialer
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if !isTLS {
		return raw, nil
	}

	helloID := cnet.ResolveTLSProfile(s.identity.TLSProfile)
	spec, err := utls.UTLSIdToSpec(helloID)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	for _, ext := range spec.Extensions {
		if alpn, ok := ext.(*utls.ALPNExtension); ok {
			alpn.AlpnProtocols = []string{"http/1.1"}
		}
	}
	uc := utls.UClient(raw, &utls.Config{
		ServerName:                         host,
		RootCAs:                            s.upstreamRootCAs,
		PreferSkipResumptionOnNilExtension: true,
	}, utls.HelloCustom)
	if err := uc.ApplyPreset(&spec); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if err := uc.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return uc, nil
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}
