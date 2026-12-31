package depscan

// The behaviour of test/security/deps.test.ts, improve-sec.test.ts and unreadable-notes.test.ts against a local mock
// of the OSV service.

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

type mockOSV struct {
	mutex sync.Mutex
	// advisories are the records by package key.
	advisories map[string][]map[string]any
	// batches are the queries of each batch request.
	batches [][]map[string]any
	details int
	// answer, when set, answers a request itself; false leaves it to the mock.
	answer func(writer http.ResponseWriter, request *http.Request, call int) bool
	calls  int
}

func (mock *mockOSV) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	mock.mutex.Lock()
	mock.calls++
	call := mock.calls
	mock.mutex.Unlock()
	if mock.answer != nil && mock.answer(writer, request, call) {
		return
	}
	mock.mutex.Lock()
	defer mock.mutex.Unlock()
	if request.URL.Path == "/v1/querybatch" {
		var body struct{ Queries []map[string]any }
		_ = json.NewDecoder(request.Body).Decode(&body)
		mock.batches = append(mock.batches, body.Queries)
		results := make([]any, len(body.Queries))
		for index, query := range body.Queries {
			identity := query["package"].(map[string]any)
			var ids []any
			for _, record := range mock.advisories[fmt.Sprintf("%v@%v", identity["name"], query["version"])] {
				ids = append(ids, map[string]any{"id": record["id"]})
			}
			results[index] = map[string]any{}
			if ids != nil {
				results[index] = map[string]any{"vulns": ids}
			}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"results": results})
		return
	}
	mock.details++
	id, _ := url.PathUnescape(strings.TrimPrefix(request.URL.Path, "/v1/vulns/"))
	for _, records := range mock.advisories {
		for _, record := range records {
			if record["id"] == id {
				_ = json.NewEncoder(writer).Encode(record)
				return
			}
		}
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{"id": id})
}

func serve(t *testing.T, mock *mockOSV) (Options, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(mock)
	t.Cleanup(server.Close)
	return optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL}), server
}

func optionsFor(t *testing.T, environment map[string]string) Options {
	return Options{
		Getenv:         func(name string) string { return environment[name] },
		LookupEnv:      func(name string) (string, bool) { value, set := environment[name]; return value, set },
		CacheDirectory: t.TempDir(),
		Now:            time.Now,
	}
}

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, contents := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const testManifest = `{
  "name": "app",
  "dependencies": {
    "alpha": "^1.0.0"
  }
}`

const testLock = `{
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "app", "dependencies": {"alpha": "^1.0.0"}},
    "node_modules/alpha": {"version": "1.0.0"},
    "node_modules/beta": {"version": "2.0.0", "dev": true}
  }
}`

func advisory(id string, extra map[string]any) map[string]any {
	record := map[string]any{"id": id, "summary": "Summary of " + id, "database_specific": map[string]any{"severity": "HIGH"}}
	for key, value := range extra {
		record[key] = value
	}
	return record
}

func affected(ranges []any, versions ...string) map[string]any {
	entry := map[string]any{"package": map[string]any{"name": "alpha", "ecosystem": "npm"}}
	if ranges != nil {
		entry["ranges"] = ranges
	}
	if versions != nil {
		entry["versions"] = versions
	}
	return map[string]any{"affected": []any{entry}}
}

func release(kind string, events ...[2]string) any {
	listed := []any{}
	for _, event := range events {
		listed = append(listed, map[string]any{event[0]: event[1]})
	}
	return map[string]any{"type": kind, "events": listed}
}

func scanProject(t *testing.T, options Options, directory string) ([]*jsv.Object, *jsv.Object, string) {
	t.Helper()
	report, printed, err := Scan(context.Background(), options, directory)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	items, _ := report.Array("findings")
	findings := make([]*jsv.Object, len(items))
	for index, item := range items {
		findings[index] = item.(*jsv.Object)
	}
	return findings, report, printed
}

func TestCVSSScores(t *testing.T) {
	for _, entry := range []struct {
		kind, vector string
		score        float64
		scored       bool
	}{
		{"CVSS_V3", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 9.8, true},
		{"CVSS_V3", "CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N", 6.1, true},
		{"CVSS_V4", "CVSS:4.0/AV:L/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H", 9.4, true},
		{"CVSS_V2", "AV:N/AC:L/Au:N/C:N/I:N/A:C", 7.8, true},
		{"CVSS_V2", "(AV:N/AC:L/Au:N/C:C/I:C/A:C)", 10, true},
		{"CVSS_V2", "AV:N/AC:L/Au:N/C:N/I:N/A:N", 0, true},
		{"CVSS_V2", "AV:N/AC:L/Au:N/C:N/I:N", 0, false},
		{"CVSS_V2", "AV:N/AC:L/Au:N/C:H/I:N/A:N", 0, false},
		{"CVSS_V2", "AV:N/AC:L/Au:N/C:N/I:N/A:N/A:C", 0, false},
		{"CVSS_V2", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 0, false},
		{"CVSS_V3", "CVSS:3.1/AV:N/AC:L", 0, false},
		{"CVSS_V4", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 0, false},
	} {
		score, scored := cvssScore(entry.kind, entry.vector)
		if scored != entry.scored || scored && score != entry.score {
			t.Errorf("%s %s = %v %t, want %v %t", entry.kind, entry.vector, score, scored, entry.score, entry.scored)
		}
	}
}

func TestUpgradeClearsEveryAdvisory(t *testing.T) {
	multiple := advisory("MULTIPLE", affected([]any{release("SEMVER", [2]string{"fixed", "2.5.0"}, [2]string{"introduced", "0"},
		[2]string{"fixed", "1.5.0"}, [2]string{"introduced", "2.0.0"})}, []string{}...))
	second := advisory("SECOND", affected([]any{release("ECOSYSTEM", [2]string{"introduced", "0"}, [2]string{"fixed", "2.1.0"})}))
	for _, record := range []map[string]any{multiple, second} {
		record["affected"].([]any)[0].(map[string]any)["versions"] = []string{}
	}
	with := func(ranges []any, versions ...string) []map[string]any {
		if versions == nil {
			versions = []string{}
		}
		return []map[string]any{multiple, second, advisory("EXTRA", affected(ranges, versions...))}
	}
	open := [2]string{"introduced", "0"}
	for name, entry := range map[string]struct {
		records []map[string]any
		fixed   string
	}{
		"every interval":    {[]map[string]any{multiple, second}, "2.5.0"},
		"git beside semver": {[]map[string]any{advisory("MIXED", affected([]any{release("GIT", open, [2]string{"fixed", "abc"}), release("SEMVER", open, [2]string{"fixed", "2.0.0"})}, []string{}...))}, "2.0.0"},
		"listed version":    {with([]any{}, "1.0.0", "2.5.0+build"), ""},
		"never fixed":       {with([]any{release("SEMVER", open)}), ""},
		"git only":          {with([]any{release("GIT", open, [2]string{"fixed", "2.0.0"})}), ""},
		"bad version":       {with([]any{release("SEMVER", open, [2]string{"fixed", "bad version"})}), ""},
		"no introduction":   {with([]any{release("SEMVER", [2]string{"fixed", "2.0.0"})}), ""},
		"limited":           {with([]any{release("SEMVER", open, [2]string{"limit", "1.3.0"}, [2]string{"limit", "2.5.0"}), release("SEMVER", open, [2]string{"last_affected", "2.4.9"})}), "2.5.0"},
	} {
		options, _ := serve(t, &mockOSV{advisories: map[string][]map[string]any{"alpha@1.0.0": entry.records}})
		findings, _, _ := scanProject(t, options, project(t, map[string]string{"package-lock.json": testLock}))
		if len(findings) != 1 || findings[0].Str("fixedVersion") != entry.fixed {
			t.Errorf("%s: fixedVersion %q, want %q", name, findings[0].Str("fixedVersion"), entry.fixed)
		}
	}
}

func TestFindingWordingAndConfidence(t *testing.T) {
	open := [2]string{"introduced", "0"}
	confirmed := affected([]any{release("SEMVER", open, [2]string{"fixed", "1.5.0"})}, []string{}...)
	options, _ := serve(t, &mockOSV{advisories: map[string][]map[string]any{
		"alpha@1.0.0": {
			func() map[string]any {
				record := advisory("CVE-2020-1", confirmed)
				record["aliases"] = []string{"GHSA-aaaa"}
				return record
			}(),
			func() map[string]any {
				record := advisory("GHSA-aaaa", confirmed)
				record["aliases"] = []string{"CVE-2020-1"}
				return record
			}(),
		},
		"beta@2.0.0": {advisory("GHSA-beta", map[string]any{"database_specific": map[string]any{}})},
	}})
	root := project(t, map[string]string{"package.json": testManifest, "package-lock.json": testLock})
	findings, report, _ := scanProject(t, options, root)
	if len(findings) != 2 {
		t.Fatalf("got %d findings", len(findings))
	}
	// Sorted by file: the lockfile before the manifest.
	beta, alpha := findings[0], findings[1]
	want := "alpha@1.0.0 has 1 known vulnerability (GHSA-aaaa), highest known severity high. Fix: npm install alpha@1.5.0"
	line, _ := alpha.Number("line")
	if alpha.Str("message") != want || alpha.Str("file") != filepath.Join(root, "package.json") || line != 4 ||
		alpha.Str("confidence") != "confirmed" {
		t.Errorf("alpha: %s", jsv.MustStringify(alpha, 1))
	}
	if beta.Str("severity") != "unknown" || beta.Str("impactLevel") != "medium" || beta.Str("confidence") != "" ||
		beta.Str("contextualReason") != devOnlyReason ||
		!strings.Contains(beta.Str("message"), "The advisory records do not establish a fixed version") {
		t.Errorf("beta: %s", jsv.MustStringify(beta, 1))
	}
	if packages, _ := report.Number("scannedPackages"); packages != 2 {
		t.Errorf("scannedPackages %v", packages)
	}
}

func TestBatchesCarryOnlyIdentities(t *testing.T) {
	var lock strings.Builder
	lock.WriteString(`{"lockfileVersion":3,"packages":{"":{}`)
	for index := range 2500 {
		fmt.Fprintf(&lock, `,"node_modules/pkg-%d":{"version":"1.0.0"}`, index)
	}
	lock.WriteString("}}")
	mock := &mockOSV{}
	options, _ := serve(t, mock)
	scanProject(t, options, project(t, map[string]string{"package-lock.json": lock.String()}))
	sizes := []int{}
	for _, batch := range mock.batches {
		sizes = append(sizes, len(batch))
	}
	if !slices.Equal(sizes, []int{1000, 1000, 500}) {
		t.Fatalf("batches %v", sizes)
	}
	first, _ := json.Marshal(mock.batches[0][0])
	if string(first) != `{"package":{"ecosystem":"npm","name":"pkg-0"},"version":"1.0.0"}` {
		t.Fatalf("query %s", first)
	}
}

func TestCacheServesForADay(t *testing.T) {
	mock := &mockOSV{advisories: map[string][]map[string]any{"alpha@1.0.0": {advisory("GHSA-aaaa", nil)}}}
	options, server := serve(t, mock)
	root := project(t, map[string]string{"package-lock.json": testLock})
	start := time.Now()
	scanAt := func(after time.Duration) int {
		options.Now = func() time.Time { return start.Add(after) }
		scanProject(t, options, root)
		return mock.calls
	}
	first := scanAt(0)
	if again := scanAt(time.Minute); first != 2 || again != 2 {
		t.Fatalf("calls %d, %d", first, again)
	}
	if later := scanAt(25 * time.Hour); later != 4 {
		t.Fatalf("calls after a day %d", later)
	}
	file := filepath.Join(options.CacheDirectory, cacheName(server.URL))
	written, err := os.ReadFile(file)
	if err != nil || !strings.HasPrefix(string(written), `{"queries":{"alpha@1.0.0":{"at":`) {
		t.Fatalf("cache %s, %v", written, err)
	}
	// An oversized cache is not read, and is replaced.
	padded := append(written, []byte(strings.Repeat(" ", maxCacheBytes))...)
	if err := os.WriteFile(file, padded, 0o600); err != nil {
		t.Fatal(err)
	}
	if calls := scanAt(25 * time.Hour); calls != 6 {
		t.Fatalf("calls with an oversized cache %d", calls)
	}
	if info, err := os.Stat(file); err != nil || info.Size() > maxCacheBytes {
		t.Fatalf("cache not replaced: %v", err)
	}
}

func TestServiceFailures(t *testing.T) {
	respond := func(status int, header, body string) func(http.ResponseWriter, *http.Request, int) bool {
		return func(writer http.ResponseWriter, _ *http.Request, _ int) bool {
			if header != "" {
				name, value, _ := strings.Cut(header, ": ")
				writer.Header().Set(name, value)
			}
			writer.WriteHeader(status)
			_, _ = writer.Write([]byte(body))
			return true
		}
	}
	for name, entry := range map[string]struct {
		answer  func(http.ResponseWriter, *http.Request, int) bool
		message string
		calls   int
	}{
		"unavailable":    {respond(503, "Retry-After: 0", ""), "answered HTTP 503", 3},
		"long wait":      {respond(503, "Retry-After: 60", ""), "answered HTTP 503", 1},
		"not retried":    {respond(404, "", ""), "answered HTTP 404", 1},
		"redirect":       {respond(302, "Location: http://127.0.0.1:9/", ""), "(fetch failed)", 1},
		"not JSON":       {respond(200, "", "<html>"), "returned an unexpected answer for", 1},
		"null":           {respond(200, "", "null"), "returned an unexpected answer for", 1},
		"malformed":      {respond(200, "", `{"results":[{"vulns":[{"id":7}]}]}`), "returned an unexpected answer for", 1},
		"short":          {respond(200, "", `{"results":[]}`), "unexpected answer to the batch query", 1},
		"endless paging": {respond(200, "", `{"results":[{"next_page_token":"more"},{"next_page_token":"more"}]}`), "kept paging", 100},
		"dropped": {func(writer http.ResponseWriter, _ *http.Request, _ int) bool {
			connection, _, _ := writer.(http.Hijacker).Hijack()
			connection.Close()
			return true
		}, "(UND_ERR_SOCKET)", 3},
	} {
		mock := &mockOSV{answer: entry.answer}
		options, _ := serve(t, mock)
		_, _, err := Scan(context.Background(), options, project(t, map[string]string{"package-lock.json": testLock}))
		if err == nil || !strings.Contains(err.Error(), entry.message) || mock.calls != entry.calls {
			t.Errorf("%s: %v after %d calls, want %q after %d", name, err, mock.calls, entry.message, entry.calls)
		}
	}
}

func TestCertificatesAreVerified(t *testing.T) {
	server := httptest.NewTLSServer(&mockOSV{})
	defer server.Close()
	root := project(t, map[string]string{"package-lock.json": testLock})
	options := optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL, "NODE_TLS_REJECT_UNAUTHORIZED": "0"})
	_, _, err := Scan(context.Background(), options, root)
	if err == nil || !strings.Contains(err.Error(), "DEPTH_ZERO_SELF_SIGNED_CERT") {
		t.Fatalf("an unknown certificate was accepted or misnamed: %v", err)
	}
	certificate := filepath.Join(t.TempDir(), "ca.pem")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certificate, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	options = optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL, "NODE_EXTRA_CA_CERTS": certificate})
	if _, _, err := Scan(context.Background(), options, root); err != nil {
		t.Fatalf("the extra certificate was not trusted: %v", err)
	}
}

func TestProxyOnlyWhenNodeWasAsked(t *testing.T) {
	var proxied []string
	var mutex sync.Mutex
	mock := &mockOSV{}
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mutex.Lock()
		proxied = append(proxied, request.URL.Host)
		mutex.Unlock()
		mock.ServeHTTP(writer, request)
	}))
	defer proxy.Close()
	root := project(t, map[string]string{"package-lock.json": testLock})
	target := "http://localhost:9"
	environment := map[string]string{"LOADWISE_OSV_URL": target, "NODE_USE_ENV_PROXY": "1", "HTTP_PROXY": proxy.URL}
	if _, _, err := Scan(context.Background(), optionsFor(t, environment), root); err != nil || len(proxied) == 0 {
		t.Fatalf("the proxy was not used: %v %v", proxied, err)
	}
	for _, without := range []map[string]string{
		{"LOADWISE_OSV_URL": target, "HTTP_PROXY": proxy.URL},
		{"LOADWISE_OSV_URL": target, "HTTP_PROXY": proxy.URL, "NODE_USE_ENV_PROXY": "1", "NO_PROXY": "example.com,localhost:9"},
	} {
		proxied = nil
		if _, _, err := Scan(context.Background(), optionsFor(t, without), root); err == nil || len(proxied) != 0 {
			t.Errorf("%v went through the proxy: %v %v", without, proxied, err)
		}
	}
}

func TestConfiguredService(t *testing.T) {
	for configured, want := range map[string]string{
		"":                             osvOrigin,
		"https://mirror.example":       "https://mirror.example",
		"HTTPS://Mirror.Example:443":   "https://mirror.example",
		"https://mirror.example:8443/": "https://mirror.example:8443",
		"http://127.1:8080":            "http://127.0.0.1:8080",
		"http://[0:0:0:0:0:0:0:1]":     "http://[::1]",
		"http://localhost":             "http://localhost",
		" https://m.example/?":         "https://m.example",
		"http://mirror.example":        "",
		"https://user@mirror.example":  "",
		"https://mirror.example/v1":    "",
		"https://mirror.example/?a":    "",
		"ftp://mirror.example":         "",
		"mirror.example":               "",
		"https://":                     "",
		"https://host:99999":           "",
	} {
		origin, _, err := configuredService(func(string) string { return configured })
		if origin != want || (err == nil) != (want != "") {
			t.Errorf("%q = %q, %v; want %q", configured, origin, err, want)
		}
	}
	for value, valid := range map[string]bool{"0": true, "86400": true, "86401": false, "-1": false, "": false, "1.5": false} {
		_, err := cacheLifetime(func(string) (string, bool) { return value, true })
		if (err == nil) != valid {
			t.Errorf("lifetime %q: %v", value, err)
		}
	}
}

func TestManifestNotes(t *testing.T) {
	mock := &mockOSV{}
	options, _ := serve(t, mock)
	yarnLock := "# yarn lockfile v1\n\n\nalpha@^1.0.0:\n  version \"1.0.0\"\n"
	_, _, silent := scanProject(t, options, project(t, map[string]string{"yarn.lock": yarnLock}))
	_, _, noted := scanProject(t, options, project(t, map[string]string{"yarn.lock": yarnLock, "package.json": "{"}))
	if silent != "" || strings.Count(noted, "(SyntaxError); direct dependencies there were not marked.") != 1 {
		t.Errorf("notes %q and %q", silent, noted)
	}
}

func TestMissingAndUnsupportedLockfiles(t *testing.T) {
	options, _ := serve(t, &mockOSV{})
	for name, entry := range map[string]struct {
		files   map[string]string
		message string
	}{
		"none":   {map[string]string{}, "No package-lock.json, npm-shrinkwrap.json"},
		"binary": {map[string]string{"bun.lockb": "x"}, "Legacy bun.lockb is not supported"},
		"broken": {map[string]string{"package-lock.json": "{"}, "JSON"},
	} {
		_, _, err := Scan(context.Background(), options, project(t, entry.files))
		if err == nil || !strings.Contains(err.Error(), entry.message) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnloadableExtraCertificatesAreNotedOnce(t *testing.T) {
	root := project(t, map[string]string{"package-lock.json": testLock, "empty.pem": "no certificate here"})
	for _, file := range []string{filepath.Join(root, "absent.pem"), filepath.Join(root, "empty.pem")} {
		options, _ := serve(t, &mockOSV{})
		base := options.Getenv
		options.Getenv = func(name string) string {
			if name == "NODE_EXTRA_CA_CERTS" {
				return file
			}
			return base(name)
		}
		_, _, printed := scanProject(t, options, root)
		if strings.Count(printed, "no certificate could be loaded from NODE_EXTRA_CA_CERTS ("+file+")") != 1 {
			t.Errorf("%s: %q", file, printed)
		}
	}
}

func TestOnlyDeliberateSkipsAreNotAGap(t *testing.T) {
	private := `{"lockfileVersion":3,"packages":{"":{},"node_modules/a":{"version":"1.0.0","resolved":"git+ssh://git@host.invalid/a.git"},` +
		`"node_modules/b":{"version":"1.0.0","resolved":"https://npm.internal.invalid/b.tgz"}}}`
	mock := &mockOSV{}
	options, _ := serve(t, mock)
	_, report, printed := scanProject(t, options, project(t, map[string]string{"package-lock.json": private}))
	coverage := report.Object("dependencyCoverage")
	onPurpose, _ := coverage.Number("skippedOnPurpose")
	unchecked, _ := coverage.Number("skippedIdentities")
	if onPurpose != 2 || unchecked != 0 || mock.calls != 0 || !strings.Contains(printed, "nothing was looked up in ") ||
		!strings.Contains(printed, "every package (2)") {
		t.Fatalf("%v on purpose, %v unchecked, %d calls: %q", onPurpose, unchecked, mock.calls, printed)
	}
}
