// Package crashreport is the opt-in crash report of lib/shared/system/sentry.ts: diagnostic metadata about Loadwise
// itself. A report never carries a failure's text, a path or anything else about the checked project. Whether a run
// opted in is checkrun.ReportsCrashes.
package crashreport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/depscan"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	sendTimeout      = 3 * time.Second
	defaultHost      = "o4512506230603776.ingest.de.sentry.io"
	defaultProjectID = "4512506234273872"
	// Public write-only client ingest key for loadwise-cli (EU); rate-limited via Sentry Spike Protection.
	defaultClientID = "0230b9fb3fe7211d2f647690dd92f6c2"
	sentTimeFormat  = "2006-01-02T15:04:05.000Z"
)

var projectIDPattern = regexp.MustCompile(`^\d+$`)

// Target is where a report goes.
type Target struct {
	EnvelopeURL, AuthHeader string
}

// Run is what a report says about the run.
type Run struct {
	// Command is the command's name, "check" when empty. NodeVersion is the launcher's, "" without one, and Platform
	// is process.platform.
	Command, Version, NodeVersion, Platform string
}

func authHeader(version, key string) string {
	return "Sentry sentry_version=7, sentry_client=loadwise/" + version + ", sentry_key=" + key
}

func loopback(host string) bool {
	if host == "localhost" || host == "::1" {
		return true
	}
	address := net.ParseIP(host)
	return address != nil && address.To4() != nil && strings.HasPrefix(host, "127.")
}

// ParseDSN is parseSentryDsn: false for an empty or malformed DSN. Plain HTTP is for this machine only.
func ParseDSN(dsn, version string) (Target, bool) {
	parsed, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil || parsed.Host == "" {
		return Target{}, false
	}
	secure := parsed.Scheme == "https" || parsed.Scheme == "http" && loopback(strings.ToLower(parsed.Hostname()))
	if !secure || parsed.User.Username() == "" || parsed.Hostname() == "" {
		return Target{}, false
	}
	segments := slices.DeleteFunc(strings.Split(parsed.EscapedPath(), "/"), func(segment string) bool { return segment == "" })
	if len(segments) == 0 || !projectIDPattern.MatchString(segments[len(segments)-1]) {
		return Target{}, false
	}
	prefix := ""
	if len(segments) > 1 {
		prefix = "/" + strings.Join(segments[:len(segments)-1], "/")
	}
	return Target{
		EnvelopeURL: parsed.Scheme + "://" + strings.ToLower(parsed.Host) + prefix + "/api/" + segments[len(segments)-1] + "/envelope/",
		AuthHeader:  authHeader(version, parsed.User.Username()),
	}, true
}

// Destination is the target of an opted-in run: LOADWISE_SENTRY_DSN, or Loadwise's own project. A test run of Node
// sends nothing.
func Destination(getenv func(string) string, version string) (Target, bool) {
	if getenv("NODE_TEST_CONTEXT") != "" {
		return Target{}, false
	}
	if dsn := getenv("LOADWISE_SENTRY_DSN"); dsn != "" {
		return ParseDSN(dsn, version)
	}
	return Target{
		EnvelopeURL: "https://" + defaultHost + "/api/" + defaultProjectID + "/envelope/",
		AuthHeader:  authHeader(version, defaultClientID),
	}, true
}

type header struct {
	EventID string `json:"event_id"`
	SentAt  string `json:"sent_at"`
}

type itemHeader struct {
	Type string `json:"type"`
}

type tags struct {
	Command  string `json:"command"`
	Node     string `json:"node,omitempty"`
	Platform string `json:"platform"`
}

type exceptionValue struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type payload struct {
	EventID     string `json:"event_id"`
	Timestamp   string `json:"timestamp"`
	Platform    string `json:"platform"`
	Level       string `json:"level"`
	Release     string `json:"release"`
	Environment string `json:"environment"`
	Tags        tags   `json:"tags"`
	Exception   struct {
		Values []exceptionValue `json:"values"`
	} `json:"exception"`
}

// Envelope is the three-line Sentry envelope of a failed run, without free-form exception data.
func Envelope(run Run, eventID string, sent time.Time, ci bool) []byte {
	sentAt := sent.UTC().Format(sentTimeFormat)
	event := payload{
		EventID: eventID, Timestamp: sentAt, Platform: "node", Level: "error", Release: "loadwise@" + run.Version,
		Environment: "local", Tags: tags{Command: run.Command, Node: run.NodeVersion, Platform: run.Platform},
	}
	if ci {
		event.Environment = "ci"
	}
	if event.Tags.Command == "" {
		event.Tags.Command = "check"
	}
	event.Exception.Values = []exceptionValue{{Type: "Error", Value: "Unexpected Loadwise error"}}
	var envelope bytes.Buffer
	encoder := json.NewEncoder(&envelope)
	for _, line := range []any{header{eventID, sentAt}, itemHeader{"event"}, event} {
		// Encode ends each value with the newline the envelope wants; these types always encode.
		_ = encoder.Encode(line)
	}
	return envelope.Bytes()
}

// Send posts the report of an opted-in run and says whether it was taken. It never fails the run.
func Send(run Run, getenv func(string) string) bool {
	target, ok := Destination(getenv, run.Version)
	if !ok {
		return false
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return false
	}
	body := Envelope(run, hex.EncodeToString(random), time.Now(), getenv("CI") != "")
	client := &http.Client{
		Transport: depscan.NodeTransport(getenv),
		// A redirect would take the report somewhere the user did not name.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	deadline, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(deadline, http.MethodPost, target.EnvelopeURL, bytes.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Content-Type", "application/x-sentry-envelope")
	request.Header.Set("X-Sentry-Auth", target.AuthHeader)
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode < 300
}
