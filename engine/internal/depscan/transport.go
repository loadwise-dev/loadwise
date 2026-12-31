package depscan

// The HTTP client of the OSV lookup, whose transport the editor download and the crash report share. It keeps what
// Node's fetch does for the user's settings: HTTP/1.1, proxies only under NODE_USE_ENV_PROXY, NODE_EXTRA_CA_CERTS, a
// 10 s connect limit and Node's error codes. Certificates are always verified. The system store is used, as Node does
// under --use-system-ca.

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const connectTimeout = 10 * time.Second

func newHTTPClient(getenv func(string) string) *http.Client {
	// A redirect is never followed: the request is refused with its status.
	return &http.Client{Transport: NodeTransport(getenv), CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// NodeTransport sends requests as Node's fetch does under the user's settings. The interface keeps callers from
// changing how certificates are verified.
func NodeTransport(getenv func(string) string) http.RoundTripper {
	dialer := &net.Dialer{Timeout: connectTimeout}
	return &http.Transport{
		DialContext:         dialer.DialContext,
		TLSClientConfig:     tlsConfig(getenv),
		TLSHandshakeTimeout: connectTimeout,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		MaxIdleConnsPerHost: detailConcurrency,
		Proxy:               proxyFor(getenv),
	}
}

// tlsConfig adds the certificates NODE_EXTRA_CA_CERTS names to the system's. A file that cannot be loaded adds none,
// which noteExtraCertificates says.
func tlsConfig(getenv func(string) string) *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if roots, ok := extraRoots(getenv("NODE_EXTRA_CA_CERTS")); ok {
		config.RootCAs = roots
	}
	return config
}

// extraRoots are the system's certificates and those of file; false when file names none that can be read.
func extraRoots(file string) (*x509.CertPool, bool) {
	if file == "" {
		return nil, false
	}
	extra, err := observed.ReadFile(file)
	if err != nil {
		return nil, false
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	return roots, roots.AppendCertsFromPEM(extra)
}

func noteExtraCertificates(getenv func(string) string, sink *notes) {
	file := getenv("NODE_EXTRA_CA_CERTS")
	if file == "" {
		return
	}
	if _, ok := extraRoots(file); !ok {
		sink.Note("Note: no certificate could be loaded from NODE_EXTRA_CA_CERTS (" + file +
			"); the dependency lookup trusted only the system's certificates.")
	}
}

var environmentProxyOption = regexp.MustCompile(`(?:^|\s)--use-env-proxy(?:$|\s)`)

// proxyFor is undici's EnvHttpProxyAgent, which fetch uses only when Node was asked to; nil otherwise. Unlike Go's own
// rule it sends loopback addresses through the proxy too, unless NO_PROXY names them.
func proxyFor(getenv func(string) string) func(*http.Request) (*url.URL, error) {
	if getenv("NODE_USE_ENV_PROXY") != "1" && !environmentProxyOption.MatchString(getenv("NODE_OPTIONS")) {
		return nil
	}
	either := func(lower, upper string) string {
		if value := getenv(lower); value != "" {
			return value
		}
		return getenv(upper)
	}
	httpProxy := either("http_proxy", "HTTP_PROXY")
	httpsProxy := either("https_proxy", "HTTPS_PROXY")
	if httpsProxy == "" {
		httpsProxy = httpProxy
	}
	noProxy := either("no_proxy", "NO_PROXY")
	return func(request *http.Request) (*url.URL, error) {
		proxy := httpProxy
		defaultPort := "80"
		if request.URL.Scheme == "https" {
			proxy, defaultPort = httpsProxy, "443"
		}
		port := request.URL.Port()
		if port == "" {
			port = defaultPort
		}
		if proxy == "" || bypassesProxy(noProxy, strings.ToLower(request.URL.Hostname()), port) {
			return nil, nil
		}
		return url.Parse(proxy)
	}
}

var noProxySeparator = regexp.MustCompile(`[,\s]+`)

var noProxyPort = regexp.MustCompile(`^(.+):(\d+)$`)

func bypassesProxy(noProxy, host, port string) bool {
	if noProxy == "*" {
		return true
	}
	return slices.ContainsFunc(noProxySeparator.Split(noProxy, -1), func(entry string) bool {
		if entry == "" {
			return false
		}
		wantedPort := ""
		if match := noProxyPort.FindStringSubmatch(entry); match != nil {
			entry, wantedPort = match[1], match[2]
		}
		if wantedPort != "" && wantedPort != port {
			return false
		}
		entry = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(entry), "*"), ".")
		entry = strings.Trim(entry, "[]")
		return host == entry || strings.HasSuffix(host, "."+entry)
	})
}

// Winsock error numbers, which Windows reports in place of the errno constants.
const (
	wsaNetworkUnreachable = syscall.Errno(10051)
	wsaConnectionAborted  = syscall.Errno(10053)
	wsaConnectionReset    = syscall.Errno(10054)
	wsaTimedOut           = syscall.Errno(10060)
	wsaConnectionRefused  = syscall.Errno(10061)
	wsaHostUnreachable    = syscall.Errno(10065)
)

var errnoCodes = []struct {
	code   string
	errnos []syscall.Errno
}{
	{"ECONNREFUSED", []syscall.Errno{syscall.ECONNREFUSED, wsaConnectionRefused}},
	{"ECONNRESET", []syscall.Errno{syscall.ECONNRESET, wsaConnectionReset}},
	{"ECONNABORTED", []syscall.Errno{syscall.ECONNABORTED, wsaConnectionAborted}},
	{"ETIMEDOUT", []syscall.Errno{syscall.ETIMEDOUT, wsaTimedOut}},
	{"EPIPE", []syscall.Errno{syscall.EPIPE}},
	{"ENETUNREACH", []syscall.Errno{syscall.ENETUNREACH, wsaNetworkUnreachable}},
	{"EHOSTUNREACH", []syscall.Errno{syscall.EHOSTUNREACH, wsaHostUnreachable}},
}

// networkErrorCode is the code Node gives the same failure; "" where fetch only says that it failed.
func networkErrorCode(err error) string {
	if code := certificateErrorCode(err); code != "" {
		return code
	}
	if lookup, ok := errors.AsType[*net.DNSError](err); ok {
		if lookup.IsNotFound {
			return "ENOTFOUND"
		}
		return "EAI_AGAIN"
	}
	var number syscall.Errno
	if errors.As(err, &number) {
		for _, known := range errnoCodes {
			if slices.Contains(known.errnos, number) {
				return known.code
			}
		}
	}
	operation, isOperation := errors.AsType[*net.OpError](err)
	switch {
	case isOperation && operation.Op == "dial" && operation.Timeout(), strings.Contains(err.Error(), "TLS handshake timeout"):
		return "UND_ERR_CONNECT_TIMEOUT"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.Contains(err.Error(), "server closed idle connection"):
		return "UND_ERR_SOCKET"
	}
	return ""
}

func certificateErrorCode(err error) string {
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return "ERR_TLS_CERT_ALTNAME_INVALID"
	}
	if invalid, ok := errors.AsType[x509.CertificateInvalidError](err); ok && invalid.Reason == x509.Expired {
		return "CERT_HAS_EXPIRED"
	}
	verification, ok := errors.AsType[*tls.CertificateVerificationError](err)
	if !ok {
		return ""
	}
	selfSigned := func(certificate *x509.Certificate) bool {
		return bytes.Equal(certificate.RawIssuer, certificate.RawSubject)
	}
	chain := verification.UnverifiedCertificates
	switch {
	case len(chain) == 0:
		return ""
	case selfSigned(chain[0]):
		return "DEPTH_ZERO_SELF_SIGNED_CERT"
	case slices.ContainsFunc(chain, selfSigned):
		return "SELF_SIGNED_CERT_IN_CHAIN"
	}
	return "UNABLE_TO_VERIFY_LEAF_SIGNATURE"
}
