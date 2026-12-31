package crashreport

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseDSN(t *testing.T) {
	for dsn, want := range map[string]string{
		"https://abc123@o4512506230603776.ingest.de.sentry.io/4512506234273872": "https://o4512506230603776.ingest.de.sentry.io/api/4512506234273872/envelope/",
		"http://key@localhost:3000/123":                                         "http://localhost:3000/api/123/envelope/",
		"http://key@127.0.0.1:3000/123":                                         "http://127.0.0.1:3000/api/123/envelope/",
		"http://key@[::1]:3000/123":                                             "http://[::1]:3000/api/123/envelope/",
		"https://key@host.test/sentry/7":                                        "https://host.test/sentry/api/7/envelope/",
		"":                                                                      "",
		"not-a-url":                                                             "",
		"https://o1.ingest.sentry.io/123":                                       "",
		"https://key@o1.ingest.sentry.io/not-numeric":                           "",
		"http://key@o1.ingest.sentry.io/123":                                    "",
		"http://key@127.example.test/123":                                       "",
	} {
		target, ok := ParseDSN(dsn, "1.2.3")
		if target.EnvelopeURL != want || ok != (want != "") {
			t.Errorf("ParseDSN(%q) = %q %v, want %q", dsn, target.EnvelopeURL, ok, want)
		}
	}
	target, _ := ParseDSN("https://abc123@host.test/1", "1.2.3")
	if target.AuthHeader != "Sentry sentry_version=7, sentry_client=loadwise/1.2.3, sentry_key=abc123" {
		t.Error(target.AuthHeader)
	}
}

func TestEnvelope(t *testing.T) {
	sent := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC)
	got := string(Envelope(Run{Command: "perf", Version: "0.6.2", NodeVersion: "v26.0.0", Platform: "linux"}, "0123", sent, true))
	want := `{"event_id":"0123","sent_at":"2026-01-02T03:04:05.006Z"}
{"type":"event"}
{"event_id":"0123","timestamp":"2026-01-02T03:04:05.006Z","platform":"node","level":"error","release":"loadwise@0.6.2","environment":"ci","tags":{"command":"perf","node":"v26.0.0","platform":"linux"},"exception":{"values":[{"type":"Error","value":"Unexpected Loadwise error"}]}}
`
	if got != want {
		t.Errorf("%s", got)
	}
}

func TestDestination(t *testing.T) {
	environment := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	if target, ok := Destination(environment(nil), "1"); !ok || !strings.HasPrefix(target.EnvelopeURL, "https://"+defaultHost+"/api/") {
		t.Error(target, ok)
	}
	if target, ok := Destination(environment(map[string]string{"LOADWISE_SENTRY_DSN": "https://c@o1.test/99"}), "1"); !ok ||
		target.EnvelopeURL != "https://o1.test/api/99/envelope/" {
		t.Error(target, ok)
	}
	for _, off := range []map[string]string{{"LOADWISE_SENTRY_DSN": "broken"}, {"NODE_TEST_CONTEXT": "child"}} {
		if target, ok := Destination(environment(off), "1"); ok {
			t.Error(off, target)
		}
	}
}

// The mock server is the only destination a test sends to.
func TestSendToALocalServer(t *testing.T) {
	var requests []string
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		requests = append(requests, request.URL.Path+" "+request.Header.Get("Content-Type")+" "+string(body))
		if status != http.StatusOK {
			response.Header().Set("Location", "/elsewhere")
		}
		response.WriteHeader(status)
	}))
	defer server.Close()
	dsn := strings.Replace(server.URL, "http://", "http://test@", 1) + "/123"
	getenv := func(name string) string { return map[string]string{"LOADWISE_SENTRY_DSN": dsn}[name] }
	run := Run{Command: "explain", Version: "1", Platform: "linux"}
	if !Send(run, getenv) || len(requests) != 1 || !strings.HasPrefix(requests[0], "/api/123/envelope/ application/x-sentry-envelope ") {
		t.Error(requests)
	}
	status = http.StatusTemporaryRedirect
	if Send(run, getenv) || len(requests) != 2 {
		t.Error("a redirect was followed or counted as sent", requests)
	}
	unreachable := func(name string) string {
		return map[string]string{"LOADWISE_SENTRY_DSN": "http://test@127.0.0.1:1/1"}[name]
	}
	if Send(run, unreachable) {
		t.Error("an unreachable server took the report")
	}
}

func TestSendFollowsNodeNetworkSettings(t *testing.T) {
	received := 0
	accept := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received++ })
	secure := httptest.NewTLSServer(accept)
	defer secure.Close()
	proxy := httptest.NewServer(accept)
	defer proxy.Close()
	certificate := filepath.Join(t.TempDir(), "ca.pem")
	content := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})
	if err := os.WriteFile(certificate, content, 0o600); err != nil {
		t.Fatal(err)
	}
	dsn := strings.Replace(secure.URL, "https://", "https://test@", 1) + "/123"
	for _, check := range []struct {
		environment map[string]string
		sent        bool
	}{
		{map[string]string{"LOADWISE_SENTRY_DSN": dsn, "NODE_TLS_REJECT_UNAUTHORIZED": "0"}, false},
		{map[string]string{"LOADWISE_SENTRY_DSN": dsn, "NODE_EXTRA_CA_CERTS": certificate}, true},
		// Nothing listens on port 1, so only the proxy can take this one.
		{map[string]string{"LOADWISE_SENTRY_DSN": "http://test@127.0.0.1:1/1", "NODE_OPTIONS": "--use-env-proxy", "HTTP_PROXY": proxy.URL}, true},
	} {
		received = 0
		getenv := func(name string) string { return check.environment[name] }
		if sent := Send(Run{Version: "1"}, getenv); sent != check.sent || (received == 1) != check.sent {
			t.Errorf("%v: sent %v, received %d", check.environment, sent, received)
		}
	}
}
