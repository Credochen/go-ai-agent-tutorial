package security

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOutboundClientEnforcesOriginAndPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	baseClient := server.Client()
	baseClient.Timeout = 250 * time.Millisecond
	client, err := NewOutboundClient(server.URL+"/v1", baseClient)
	if err != nil {
		t.Fatal(err)
	}
	if client.Timeout != baseClient.Timeout {
		t.Fatal("HTTP timeout was not preserved")
	}
	response, err := client.Get(server.URL + "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	for _, target := range []string{
		"https://example.com/v1/chat/completions",
		"http://127.0.0.2/v1/chat/completions",
		server.URL + "/other/chat/completions",
		"http://user:password@" + server.Listener.Addr().String() + "/v1/chat/completions",
		"file:///tmp/secrets",
	} {
		t.Run(target, func(t *testing.T) {
			if _, err := client.Get(target); !errors.Is(err, ErrOutboundDenied) {
				t.Fatalf("target %q error = %v, want ErrOutboundDenied", target, err)
			}
		})
	}
}

func TestOutboundClientChecksEveryRedirect(t *testing.T) {
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/start" {
			http.Redirect(w, r, "/v1/redirected", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer allowed.Close()
	denied := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer denied.Close()
	client, err := NewOutboundClient(allowed.URL+"/v1", allowed.Client())
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(allowed.URL + "/v1/start")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()

	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, denied.URL+"/secret", http.StatusFound)
	}))
	defer redirectServer.Close()
	redirectClient, err := NewOutboundClient(redirectServer.URL, redirectServer.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := redirectClient.Get(redirectServer.URL); !errors.Is(err, ErrOutboundDenied) {
		t.Fatalf("redirect bypass error = %v, want ErrOutboundDenied", err)
	}
}

func TestSecureDialRejectsDNSRebinding(t *testing.T) {
	resolver := fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}}
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("dialer called with a forbidden resolved IP")
		return nil, nil
	}}
	policy := &outboundPolicy{scheme: "https", hostname: "allowed.example"}
	secured := withSafeDial(transport, policy, resolver)
	if _, err := secured.DialContext(context.Background(), "tcp", "allowed.example:443"); !errors.Is(err, ErrOutboundDenied) {
		t.Fatalf("DNS rebinding error = %v, want ErrOutboundDenied", err)
	}
}

func TestSecureDialDisablesProxyAndAlternateTLSDial(t *testing.T) {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialTLS: func(string, string) (net.Conn, error) {
			t.Fatal("custom DialTLS must not execute")
			return nil, nil
		},
	}
	policy := &outboundPolicy{scheme: "https", hostname: "allowed.example"}
	secured := withSafeDial(transport, policy, fakeResolver{})
	if secured.Proxy != nil {
		t.Fatal("environment proxy bypasses validated direct dialing")
	}
	if secured.DialTLS != nil {
		t.Fatal("legacy DialTLS bypasses validated direct dialing")
	}
}

func TestInternalSecureDialAllowsOnlyExplicitPrivateService(t *testing.T) {
	resolver := fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP("172.18.0.5")}}}
	var dialed string
	transport := &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		return nil, errors.New("stop after address check")
	}}
	policy := &outboundPolicy{scheme: "http", hostname: "qdrant", allowPrivate: true}
	secured := withSafeDial(transport, policy, resolver)
	_, _ = secured.DialContext(context.Background(), "tcp", "qdrant:6333")
	if dialed != "172.18.0.5:6333" {
		t.Fatalf("internal dialed address = %q", dialed)
	}
}

func TestInternalSecureDialStillRejectsLoopback(t *testing.T) {
	resolver := fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}}
	dialed := false
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, nil
	}}
	policy := &outboundPolicy{scheme: "http", hostname: "localhost", allowPrivate: true}
	secured := withSafeDial(transport, policy, resolver)
	if _, err := secured.DialContext(context.Background(), "tcp", "localhost:6333"); !errors.Is(err, ErrOutboundDenied) || dialed {
		t.Fatalf("internal loopback err=%v dialed=%v", err, dialed)
	}
}

func TestSecureDialRejectsSpecialUseIPs(t *testing.T) {
	for _, rawIP := range []string{"100.64.0.1", "198.18.0.1", "2001:db8::1", "fec0::1"} {
		t.Run(rawIP, func(t *testing.T) {
			resolver := fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP(rawIP)}}}
			transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
				t.Fatal("dialer called with a special-use IP")
				return nil, nil
			}}
			policy := &outboundPolicy{scheme: "https", hostname: "allowed.example"}
			secured := withSafeDial(transport, policy, resolver)
			if _, err := secured.DialContext(context.Background(), "tcp", "allowed.example:443"); !errors.Is(err, ErrOutboundDenied) {
				t.Fatalf("special-use IP error = %v, want ErrOutboundDenied", err)
			}
		})
	}
}

func TestSecureDialUsesValidatedIP(t *testing.T) {
	resolver := fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}}
	var dialed string
	transport := &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		return nil, errors.New("stop after address check")
	}}
	policy := &outboundPolicy{scheme: "https", hostname: "allowed.example"}
	secured := withSafeDial(transport, policy, resolver)
	_, _ = secured.DialContext(context.Background(), "tcp", "allowed.example:443")
	if dialed != "93.184.216.34:443" {
		t.Fatalf("dialed address = %q, want validated IP", dialed)
	}
}

type fakeResolver struct {
	ips []net.IPAddr
}

func (r fakeResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return r.ips, nil
}

func TestOutboundClientRejectsUnverifiableTransport(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("must not execute")
	})}
	if _, err := NewOutboundClient("https://example.com/v1", client); !errors.Is(err, ErrOutboundDenied) {
		t.Fatalf("custom transport error = %v, want ErrOutboundDenied", err)
	}
}

func TestOutboundClientWithHeadersUsesSecureBase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subject") != "local-http" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client, err := NewOutboundClientWithHeaders(server.URL, http.Header{"X-Subject": []string{"local-http"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("header request status = %d", response.StatusCode)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewOutboundClientRejectsNonLoopbackHTTP(t *testing.T) {
	if _, err := NewOutboundClient("http://192.168.1.10/v1", nil); !errors.Is(err, ErrOutboundDenied) {
		t.Fatalf("private HTTP error = %v, want ErrOutboundDenied", err)
	}
}

func TestNewInternalOutboundClientRequiresExplicitHost(t *testing.T) {
	if _, err := NewInternalOutboundClient("http://qdrant:6333", nil); err != nil {
		t.Fatalf("explicit internal service rejected: %v", err)
	}
	if _, err := NewInternalOutboundClient("http://user@qdrant:6333", nil); !errors.Is(err, ErrOutboundDenied) {
		t.Fatalf("internal userinfo error = %v", err)
	}
}
