// Package proxy implements Cobalt's loopback-only privacy & mod MITM proxy.
package proxy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultCertCacheSize is the default bounded LRU capacity for per-host leaf certs.
	DefaultCertCacheSize = 512

	caValidity   = 24 * time.Hour
	leafValidity = 24 * time.Hour
	clockSkew    = 5 * time.Minute
)

type cachedLeaf struct {
	host      string
	cert      *tls.Certificate
	expiresAt time.Time
	lastUsed  atomic.Int64 // unix nanos for lock-free RLock LRU tracking
}

// CA is an ephemeral, in-memory ECDSA P-256 Certificate Authority with a fast,
// concurrency-safe, bounded LRU cache of dynamically minted per-host leaf certificates.
// Keys and certificates are never written to disk or installed in any system trust store.
type CA struct {
	caCert    *x509.Certificate
	caKey     *ecdsa.PrivateKey
	caCertPEM []byte

	maxEntries int
	mu         sync.RWMutex
	entries    map[string]*cachedLeaf
}

// NewCA generates a fresh ephemeral ECDSA P-256 CA valid for 24 hours.
// If maxEntries <= 0, DefaultCertCacheSize (512) is used.
func NewCA(maxEntries int) (*CA, error) {
	if maxEntries <= 0 {
		maxEntries = DefaultCertCacheSize
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("proxy ca: generate key: %w", err)
	}

	serial, err := randomSerial()
	if err != nil {
		return nil, fmt.Errorf("proxy ca: generate serial: %w", err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&caKey.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("proxy ca: marshal public key: %w", err)
	}
	ski := sha256.Sum256(pubDER)

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Cobalt Local Privacy Proxy CA",
			Organization: []string{"Cobalt Privacy Browser"},
		},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		SubjectKeyId:          ski[:20],
	}

	caDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("proxy ca: create certificate: %w", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, fmt.Errorf("proxy ca: parse certificate: %w", err)
	}

	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: caDER,
	})

	return &CA{
		caCert:     caCert,
		caKey:      caKey,
		caCertPEM:  pemBytes,
		maxEntries: maxEntries,
		entries:    make(map[string]*cachedLeaf, 64),
	}, nil
}

// CACertPEM returns a copy of the ephemeral CA certificate in PEM format.
func (c *CA) CACertPEM() []byte {
	out := make([]byte, len(c.caCertPEM))
	copy(out, c.caCertPEM)
	return out
}

// CACert returns the parsed ephemeral CA x509.Certificate.
func (c *CA) CACert() *x509.Certificate {
	return c.caCert
}

// CacheLen returns the current number of cached leaf certificates.
func (c *CA) CacheLen() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// GetCertificate implements tls.Config.GetCertificate, dynamically minting and
// caching an ECDSA P-256 leaf certificate for hello.ServerName.
func (c *CA) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello == nil {
		return nil, errors.New("proxy ca: nil ClientHelloInfo")
	}
	host := strings.TrimSpace(hello.ServerName)
	if host == "" {
		return nil, errors.New("proxy ca: empty SNI server name")
	}
	return c.CertForHost(host)
}

// CertForHost returns a cached or freshly minted ECDSA P-256 leaf certificate
// for host (either a DNS hostname or an IP literal).
func (c *CA) CertForHost(rawHost string) (*tls.Certificate, error) {
	host, err := normalizeCertHost(rawHost)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	nowNano := now.UnixNano()

	// Fast path: concurrent read lookup without writer contention.
	c.mu.RLock()
	if entry, ok := c.entries[host]; ok && now.Before(entry.expiresAt) {
		entry.lastUsed.Store(nowNano)
		cert := entry.cert
		c.mu.RUnlock()
		return cert, nil
	}
	c.mu.RUnlock()

	// Slow path: mint leaf cert outside lock to avoid blocking concurrent hits.
	cert, expiresAt, err := c.mintLeaf(host, now)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Re-check in case another goroutine minted the same host concurrently.
	if existing, ok := c.entries[host]; ok && now.Before(existing.expiresAt) {
		existing.lastUsed.Store(nowNano)
		return existing.cert, nil
	}

	if len(c.entries) >= c.maxEntries {
		c.evictOldestLocked()
	}

	entry := &cachedLeaf{
		host:      host,
		cert:      cert,
		expiresAt: expiresAt,
	}
	entry.lastUsed.Store(nowNano)
	c.entries[host] = entry
	return cert, nil
}

func (c *CA) evictOldestLocked() {
	var oldestKey string
	var oldestTime int64
	first := true
	for k, e := range c.entries {
		t := e.lastUsed.Load()
		if first || t < oldestTime {
			first = false
			oldestTime = t
			oldestKey = k
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}

func (c *CA) mintLeaf(host string, now time.Time) (*tls.Certificate, time.Time, error) {
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("proxy ca: generate leaf key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("proxy ca: generate leaf serial: %w", err)
	}

	notAfter := now.Add(leafValidity)
	if notAfter.After(c.caCert.NotAfter) {
		notAfter = c.caCert.NotAfter
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: host,
		},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}

	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, tmpl, c.caCert, &leafKey.PublicKey, c.caKey)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("proxy ca: sign leaf for %q: %w", host, err)
	}
	leafCert, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("proxy ca: parse leaf for %q: %w", host, err)
	}

	tlsCert := &tls.Certificate{
		Certificate: [][]byte{leafDER},
		PrivateKey:  leafKey,
		Leaf:        leafCert,
	}
	// Refresh slightly before actual NotAfter so we never serve an almost-expired cert.
	cacheExpiry := notAfter.Add(-time.Minute)
	return tlsCert, cacheExpiry, nil
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	for {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return nil, err
		}
		if n.Sign() > 0 {
			return n, nil
		}
	}
}

func normalizeCertHost(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	if h == "" {
		return "", errors.New("proxy ca: empty host")
	}
	if strings.ContainsAny(h, "/\\ \t\r\n@") {
		return "", fmt.Errorf("proxy ca: invalid host %q", raw)
	}
	// Strip brackets for IPv6 literals or host:port if caller passed one.
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	} else if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "" || len(h) > 253 {
		return "", fmt.Errorf("proxy ca: invalid host %q", raw)
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.String(), nil
	}
	return h, nil
}
