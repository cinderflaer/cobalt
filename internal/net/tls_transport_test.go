package net

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cinderflaer/cobalt/internal/config"
	"github.com/cinderflaer/cobalt/internal/types"
)

func newTLS13TestServer(t *testing.T, enableH2 bool, minVer, maxVer uint16, closeConn bool, handler http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if closeConn && r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close")
		}
		handler.ServeHTTP(w, r)
	}))
	ts.EnableHTTP2 = enableH2
	ts.TLS = &tls.Config{
		MinVersion:             minVer,
		MaxVersion:             maxVer,
		SessionTicketsDisabled: false,
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts
}

// TestTLSRepeatHandshakeSessionResumptionNoPanic regresses a uTLS panic in
// sessionController.initPskExt when a second TLS handshake to the same host
// hits a populated TLS 1.3 ClientSessionCache via HelloCustom (dialH1TLS) or
// preset ClientHelloID (dialTLS).
func TestTLSRepeatHandshakeSessionResumptionNoPanic(t *testing.T) {
	for _, enableH2 := range []bool{false, true} {
		name := "h1_tls13"
		if enableH2 {
			name = "h2_tls13"
		}
		t.Run(name, func(t *testing.T) {
			var handshakes atomic.Int32
			var conns sync.Map
			ts := newTLS13TestServer(t, enableH2, tls.VersionTLS13, tls.VersionTLS13, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 {
					t.Errorf("expected TLS 1.3, got %v", r.TLS)
				}
				if _, loaded := conns.LoadOrStore(r.RemoteAddr, true); !loaded {
					handshakes.Add(1)
				}
				fmt.Fprintf(w, "ok-%s", r.Proto)
			}))

			cfg := config.Default()
			ft := NewFirefoxTransport(cfg, TransportOptions{RootCAs: poolFor(ts)})
			defer ft.Close()
			c := NewClient(cfg, WithTransport(ft), WithDisableBackgroundDecoys())
			defer c.Close()

			// Sequential requests forcing a brand-new TLS handshake on every call.
			// Handshake #1 populates ClientSessionCache with a TLS 1.3 NewSessionTicket;
			// handshakes #2..#4 hit the cached ticket.
			for i := 0; i < 4; i++ {
				resp, err := c.Fetch(context.Background(), &types.FetchRequest{
					URL:         fmt.Sprintf("%s/seq/%d", ts.URL, i),
					BypassCache: true,
				})
				if err != nil {
					t.Fatalf("seq request %d failed: %v", i, err)
				}
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("seq request %d status = %d", i, resp.StatusCode)
				}
				// Force idle h2/h1 conns closed so the next iteration must perform a fresh TLS handshake.
				ft.CloseIdleConnections()
			}

			if got := handshakes.Load(); got < 4 {
				t.Fatalf("expected at least 4 distinct TLS handshakes, got %d", got)
			}

			// Concurrent requests forcing parallel fresh TLS handshakes against the warm session cache.
			const workers = 8
			var wg sync.WaitGroup
			errs := make(chan error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					resp, err := c.Fetch(context.Background(), &types.FetchRequest{
						URL:         fmt.Sprintf("%s/conc/%d", ts.URL, idx),
						BypassCache: true,
					})
					if err != nil {
						errs <- fmt.Errorf("worker %d: %w", idx, err)
						return
					}
					if resp.StatusCode != http.StatusOK {
						errs <- fmt.Errorf("worker %d: status %d", idx, resp.StatusCode)
					}
				}(i)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}

			// Directly exercise both dialTLS(h1Only=false) and dialTLS(h1Only=true)
			// against the populated session cache.
			addr := ts.Listener.Addr().String()
			for _, h1Only := range []bool{false, true} {
				uc, err := ft.dialTLS(context.Background(), addr, h1Only)
				if err != nil {
					t.Fatalf("direct dialTLS(h1Only=%v) failed: %v", h1Only, err)
				}
				_ = uc.Close()
			}
		})
	}
}

// TestTLSAllFirefoxProfilesRepeatHandshakeNoPanic verifies that every supported
// Firefox TLS profile handles repeated TLS 1.3 and TLS 1.2 handshakes with
// session tickets enabled without panicking.
func TestTLSAllFirefoxProfilesRepeatHandshakeNoPanic(t *testing.T) {
	profiles := []string{
		"Firefox_Auto",
		"Firefox_120",
		"Firefox_105",
		"Firefox_102",
		"Firefox_99",
		"Firefox_65",
		"Firefox_63",
		"Firefox_56",
		"Firefox_55",
	}
	for _, maxVer := range []uint16{tls.VersionTLS13, tls.VersionTLS12} {
		verName := "tls13"
		if maxVer == tls.VersionTLS12 {
			verName = "tls12"
		}
		tsH1 := newTLS13TestServer(t, false, tls.VersionTLS12, maxVer, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		tsH2 := newTLS13TestServer(t, true, tls.VersionTLS12, maxVer, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		for _, prof := range profiles {
			t.Run(verName+"/"+prof, func(t *testing.T) {
				ts := tsH1
				if prof == "Firefox_102" {
					// uTLS HelloFirefox_102 advertises only ["h2"] in ALPN on initial dial.
					ts = tsH2
				}
				cfg := config.Default()
				cfg.Firefox.TLSProfile = prof
				ft := NewFirefoxTransport(cfg, TransportOptions{RootCAs: poolFor(ts)})
				defer ft.Close()
				c := NewClient(cfg, WithTransport(ft), WithDisableBackgroundDecoys())
				defer c.Close()

				for i := 0; i < 3; i++ {
					resp, err := c.Fetch(context.Background(), &types.FetchRequest{
						URL:         fmt.Sprintf("%s/%s/%d", ts.URL, prof, i),
						BypassCache: true,
					})
					if err != nil {
						t.Fatalf("profile %s iter %d failed: %v", prof, i, err)
					}
					if resp.StatusCode != http.StatusOK {
						t.Fatalf("profile %s iter %d status = %d", prof, i, resp.StatusCode)
					}
					ft.CloseIdleConnections()
				}
				// Also verify h1Only (HelloCustom) dial with the warm session cache never panics.
				uc, err := ft.dialTLS(context.Background(), ts.Listener.Addr().String(), true)
				if err != nil {
					t.Fatalf("profile %s h1Only dialTLS failed: %v", prof, err)
				}
				_ = uc.Close()
			})
		}
	}
}
