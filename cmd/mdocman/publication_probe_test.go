package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mdocman/internal/publishedsite"
)

func publicationTLSProbeServer(t *testing.T, hello func(*tls.ClientHelloInfo) (*tls.Config, error)) *httptest.Server {
	t.Helper()
	remote := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mdoc-Site-Protocol", "1")
		w.Header().Set("X-Mdoc-Site-Base-Path", "/")
		w.Header().Set("X-Mdoc-Site-ID", "site-id")
		w.Header().Set("X-Mdoc-Site-Directory", "/srv/site-id/public")
	}))
	remote.Config.ErrorLog = log.New(io.Discard, "", 0)
	remote.TLS = &tls.Config{GetConfigForClient: hello}
	remote.StartTLS()
	t.Cleanup(remote.Close)
	return remote
}

func publicationProbeTrustServer(t *testing.T, remote *httptest.Server, handshakeTimeout time.Duration) {
	t.Helper()
	transport := remote.Client().Transport.(*http.Transport).Clone()
	transport.TLSHandshakeTimeout = handshakeTimeout
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() {
		http.DefaultTransport = previous
		transport.CloseIdleConnections()
	})
}

func TestPublicationGatewayWaitsBeyondDefaultTLSHandshakeTimeout(t *testing.T) {
	var handshakes atomic.Int32
	remote := publicationTLSProbeServer(t, func(*tls.ClientHelloInfo) (*tls.Config, error) {
		handshakes.Add(1)
		// Simulate on-demand issuance taking longer than the transport's limit.
		time.Sleep(80 * time.Millisecond)
		return nil, nil
	})
	publicationProbeTrustServer(t, remote, 5*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := checkPublicationSiteGateway(ctx, remote.URL, "site-id", "/srv/site-id/public"); err != nil {
		t.Fatal(err)
	}
	if handshakes.Load() != 1 {
		t.Fatalf("slow but valid handshake was restarted %d times", handshakes.Load())
	}
	if http.DefaultTransport.(*http.Transport).TLSHandshakeTimeout != 5*time.Millisecond {
		t.Fatal("probe mutated the shared default transport")
	}
}

func TestPublicationGatewayRetriesTemporaryTLSFailure(t *testing.T) {
	var handshakes atomic.Int32
	remote := publicationTLSProbeServer(t, func(*tls.ClientHelloInfo) (*tls.Config, error) {
		if handshakes.Add(1) == 1 {
			return nil, errors.New("certificate is still being provisioned")
		}
		return nil, nil
	})
	publicationProbeTrustServer(t, remote, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := checkPublicationSiteGateway(ctx, remote.URL, "site-id", "/srv/site-id/public"); err != nil {
		t.Fatal(err)
	}
	if handshakes.Load() != 2 {
		t.Fatalf("temporary failure did not recover: %d handshakes", handshakes.Load())
	}
}

func TestPublicationGatewayStopsRetryingWhenCanceledOrCertificateUntrusted(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		remote := publicationTLSProbeServer(t, func(*tls.ClientHelloInfo) (*tls.Config, error) {
			return nil, errors.New("certificate not ready")
		})
		publicationProbeTrustServer(t, remote, time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		started := time.Now()
		err := checkPublicationSiteGateway(ctx, remote.URL, "site-id", "/srv/site-id/public")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
			t.Fatalf("probe ignored cancellation: %v", err)
		}
	})
	t.Run("untrusted", func(t *testing.T) {
		var handshakes atomic.Int32
		remote := publicationTLSProbeServer(t, func(*tls.ClientHelloInfo) (*tls.Config, error) {
			handshakes.Add(1)
			return nil, nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := checkPublicationSiteGateway(ctx, remote.URL, "site-id", "/srv/site-id/public")
		var verificationError *tls.CertificateVerificationError
		if !errors.As(err, &verificationError) || handshakes.Load() != 1 {
			t.Fatalf("untrusted certificate was accepted or retried: %v, %d handshakes", err, handshakes.Load())
		}
	})
}

func TestPublicationGatewayRetriesTemporaryHTTPFailureButRejectsWrongIdentity(t *testing.T) {
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("X-Mdoc-Site-Protocol", "1")
		w.Header().Set("X-Mdoc-Site-Base-Path", "/")
		w.Header().Set("X-Mdoc-Site-ID", "site-id")
		w.Header().Set("X-Mdoc-Site-Directory", "/srv/site-id/public")
	}))
	defer remote.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := checkPublicationSiteGateway(ctx, remote.URL, "site-id", "/srv/site-id/public"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("temporary HTTP failure not retried")
	}
	if err := checkPublicationSiteGateway(ctx, remote.URL, "other-id", "/srv/site-id/public"); err == nil || calls.Load() != 3 {
		t.Fatal("wrong knowledge-base identity was accepted or retried")
	}
}

func TestPublicationAvailabilityDetectsMissingOrMismatchedProtectedArtifacts(t *testing.T) {
	root := t.TempDir()
	registration := publishedsite.Registration{ID: "site-id", Host: "lucky.doc.raoqu.cc", PasswordProtected: true}
	if err := publishedsite.Register(root, publishedsite.DefaultDomain, registration); err != nil {
		t.Fatal(err)
	}
	gateway := publishedsite.NewGateway(root, publishedsite.DefaultDomain)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = registration.Host
		gateway.ServeHTTP(w, r)
	}))
	defer remote.Close()
	config := publicationConfig{BaseURL: remote.URL + "/", SiteID: registration.ID, PasswordProtected: true}
	ctx := context.Background()
	dir := filepath.Join(root, registration.ID, "public")
	// A valid routing health probe must not imply a successful publication.
	if err := checkPublicationSiteGateway(ctx, remote.URL, registration.ID, dir); err != nil {
		t.Fatal(err)
	}
	if err := checkPublicationAvailability(ctx, config); err == nil {
		t.Fatal("missing protected bundle reported as successful publication")
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("PRIVATE_BODY"), 0600); err != nil {
		t.Fatal(err)
	}
	credentials, err := publishedsite.NewCredentials("a-valid-test-password")
	if err != nil {
		t.Fatal(err)
	}
	if err = publishedsite.Seal(dir, credentials); err != nil {
		t.Fatal(err)
	}
	if err = checkPublicationAvailability(ctx, config); err == nil {
		t.Fatal("missing private access configuration was accepted")
	}
	if err = writePublicationJSON(dir+".access.json", credentials); err != nil {
		t.Fatal(err)
	}
	if err = checkPublicationAvailability(ctx, config); err != nil {
		t.Fatal(err)
	}
	credentials.Key = "invalid-key"
	if err = writePublicationJSON(dir+".access.json", credentials); err != nil {
		t.Fatal(err)
	}
	if err = checkPublicationAvailability(ctx, config); err == nil {
		t.Fatal("broken protected deployment reported as successful")
	}
}
