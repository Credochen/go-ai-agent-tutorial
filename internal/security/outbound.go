package security

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
)

var ErrOutboundDenied = errors.New("outbound destination is not allowed")

type outboundPolicy struct {
	scheme       string
	hostname     string
	port         string
	pathPrefix   string
	allowPrivate bool
}

func NewOutboundClient(baseURL string, client *http.Client) (*http.Client, error) {
	return newOutboundClient(baseURL, client, false)
}

// NewInternalOutboundClient permits private IPs only for an explicitly configured internal service host.
func NewInternalOutboundClient(baseURL string, client *http.Client) (*http.Client, error) {
	return newOutboundClient(baseURL, client, true)
}

func newOutboundClient(baseURL string, client *http.Client, internal bool) (*http.Client, error) {
	policy, err := newPolicy(baseURL, internal)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{}
	}
	if client.Transport != nil {
		if _, ok := client.Transport.(*http.Transport); !ok {
			return nil, ErrOutboundDenied
		}
	}
	clone := *client
	transport := clone.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if defaultTransport, ok := transport.(*http.Transport); ok {
		transport = withSafeDial(defaultTransport, policy, net.DefaultResolver)
	}
	clone.Transport = outboundRoundTripper{policy: policy, base: transport}
	previousRedirect := clone.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := policy.validate(req.URL); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &clone, nil
}

func NewOutboundClientWithHeaders(
	baseURL string,
	headers http.Header,
	client *http.Client,
) (*http.Client, error) {
	secured, err := NewOutboundClient(baseURL, client)
	if err != nil {
		return nil, err
	}
	secured.Transport = headerRoundTripper{base: secured.Transport, headers: headers.Clone()}
	return secured, nil
}

type headerRoundTripper struct {
	base    http.RoundTripper
	headers http.Header
}

func (t headerRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header = request.Header.Clone()
	for name, values := range t.headers {
		clone.Header.Del(name)
		for _, value := range values {
			clone.Header.Add(name, value)
		}
	}
	return t.base.RoundTrip(clone)
}

func newOutboundPolicy(raw string) (*outboundPolicy, error) {
	return newPolicy(raw, false)
}

func newPolicy(raw string, internal bool) (*outboundPolicy, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, ErrOutboundDenied
	}
	policy := &outboundPolicy{
		scheme: strings.ToLower(parsed.Scheme), hostname: strings.ToLower(parsed.Hostname()),
		port: effectivePort(parsed), pathPrefix: parsed.Path, allowPrivate: internal,
	}
	if policy.pathPrefix == "" {
		policy.pathPrefix = "/"
	}
	if err := policy.validate(parsed); err != nil {
		return nil, err
	}
	return policy, nil
}

func (p outboundPolicy) validate(target *url.URL) error {
	if target == nil || target.User != nil || !target.IsAbs() ||
		!strings.EqualFold(target.Scheme, p.scheme) ||
		!strings.EqualFold(target.Hostname(), p.hostname) || effectivePort(target) != p.port {
		return ErrOutboundDenied
	}
	if target.Scheme != "https" && target.Scheme != "http" {
		return ErrOutboundDenied
	}
	if target.Scheme == "http" && !isLoopback(target.Hostname()) && !p.allowPrivate {
		return ErrOutboundDenied
	}
	targetPath := target.Path
	if targetPath == "" {
		targetPath = "/"
	}
	if path.Clean(targetPath) != targetPath {
		return ErrOutboundDenied
	}
	prefix := strings.TrimSuffix(p.pathPrefix, "/")
	if prefix == "" {
		return nil
	}
	if targetPath != prefix && !strings.HasPrefix(targetPath, prefix+"/") {
		return ErrOutboundDenied
	}
	return nil
}

func effectivePort(target *url.URL) string {
	if port := target.Port(); port != "" {
		return port
	}
	if strings.EqualFold(target.Scheme, "https") {
		return "443"
	}
	if strings.EqualFold(target.Scheme, "http") {
		return "80"
	}
	return ""
}

func isLoopback(hostname string) bool {
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(hostname)
	return ip != nil && ip.IsLoopback()
}

type ipResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

func withSafeDial(transport *http.Transport, policy *outboundPolicy, resolver ipResolver) *http.Transport {
	clone := transport.Clone()
	clone.Proxy = nil
	clone.DialTLS = nil
	originalDial := clone.DialContext
	if originalDial == nil {
		dialer := &net.Dialer{}
		originalDial = dialer.DialContext
	}
	clone.DialTLSContext = nil
	clone.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrOutboundDenied
		}
		var addresses []net.IPAddr
		if ip := net.ParseIP(host); ip != nil {
			addresses = []net.IPAddr{{IP: ip}}
		} else {
			addresses, err = resolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
		}
		allowLoopback := policy.scheme == "http" && isLoopback(policy.hostname) && !policy.allowPrivate
		var lastErr error
		for _, candidate := range addresses {
			ip := candidate.IP
			allowed := ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
				!ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !isSpecialUseIP(ip)
			if allowLoopback && ip.IsLoopback() {
				allowed = true
			}
			if policy.allowPrivate && ip.IsGlobalUnicast() && ip.IsPrivate() && !isSpecialUseIP(ip) {
				allowed = true
			}
			if !allowed {
				continue
			}
			connection, dialErr := originalDial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrOutboundDenied
	}
	return clone
}

var specialUseIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fec0::/10"),
}

func isSpecialUseIP(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	address = address.Unmap()
	for _, prefix := range specialUseIPPrefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

type outboundRoundTripper struct {
	policy *outboundPolicy
	base   http.RoundTripper
}

func (t outboundRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.policy.validate(req.URL); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}
