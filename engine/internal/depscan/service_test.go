package depscan

// Retries, timeouts, paging and the answer cache (test/security/deps.test.ts and improve-sec.test.ts), and the
// manifest lines a finding points to.

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	batchFound = `{"results":[{"vulns":[{"id":"LOCAL-1"}]}]}`
	detailBody = `{"id":"LOCAL-1"}`
)

func one(name string) []queried { return []queried{{name: name, version: "1.0.0", ecosystem: "npm"}} }

// scripted answers the calls in order; the last step repeats.
func scripted(t *testing.T, steps ...http.HandlerFunc) (Options, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		steps[min(int(calls.Add(1)), len(steps))-1](writer, request)
	}))
	t.Cleanup(server.Close)
	return optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL}), calls
}

func reply(status int, retryAfter, body string, delay time.Duration) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		// The body is read first, so that a cancelled request is noticed.
		_, _ = io.Copy(io.Discard, request.Body)
		time.Sleep(delay)
		if retryAfter != "" {
			writer.Header().Set("Retry-After", retryAfter)
		}
		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, body)
	}
}

func shortenTimeout(t *testing.T, timeout time.Duration) {
	previous := requestTimeout
	requestTimeout = timeout
	t.Cleanup(func() { requestTimeout = previous })
}

func TestTransientAnswersAreRetried(t *testing.T) {
	options, calls := scripted(t, reply(429, "0", "", 0), reply(200, "", batchFound, 0), reply(503, "0", "", 0),
		reply(200, "", detailBody, 0))
	found, err := findVulnerabilities(context.Background(), options, one("local"))
	if err != nil || len(found["local@1.0.0"]) != 1 || calls.Load() != 4 {
		t.Fatalf("%v %v after %d calls", found, err, calls.Load())
	}
}

func TestEachRequestHasItsOwnTimeout(t *testing.T) {
	shortenTimeout(t, time.Second)
	options, calls := scripted(t, reply(200, "", batchFound, 600*time.Millisecond),
		reply(200, "", detailBody, 600*time.Millisecond))
	if _, err := findVulnerabilities(context.Background(), options, one("local")); err != nil || calls.Load() != 2 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}

func TestRetriesShareOneAllowance(t *testing.T) {
	shortenTimeout(t, 2*time.Second)
	options, calls := scripted(t, reply(429, "0", "", 0), reply(200, "", batchFound, 1200*time.Millisecond),
		reply(503, "1", "", 0), reply(200, "", detailBody, 0))
	_, err := findVulnerabilities(context.Background(), options, one("local"))
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") || calls.Load() != 3 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}

func TestOverlappingRetriesSpendTheSameTime(t *testing.T) {
	budget := &retryBudget{remaining: time.Hour}
	first := budget.enter(context.Background())
	second := budget.enter(context.Background())
	if first != second {
		t.Fatal("concurrent retries got separate windows")
	}
	time.Sleep(50 * time.Millisecond)
	budget.leave()
	if first.context.Err() != nil {
		t.Fatal("the window closed while a retry was still running")
	}
	budget.leave()
	if budget.remaining >= time.Hour || budget.remaining < time.Hour-time.Minute {
		t.Fatalf("remaining %v", budget.remaining)
	}
}

func drop(writer http.ResponseWriter, _ *http.Request) {
	connection, _, _ := writer.(http.Hijacker).Hijack()
	_ = connection.Close()
}

func TestTransportFailuresAreRetriedButCertificateFailuresAreNot(t *testing.T) {
	options, calls := scripted(t, drop, reply(200, "", `{"results":[{}]}`, 0))
	if _, err := findVulnerabilities(context.Background(), options, one("local")); err != nil || calls.Load() != 2 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
	connections := &atomic.Int32{}
	server := httptest.NewUnstartedServer(&mockOSV{})
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()
	_, err := findVulnerabilities(context.Background(),
		optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL}), one("local"))
	if err == nil || connections.Load() != 1 {
		t.Fatalf("%v after %d connections", err, connections.Load())
	}
}

func TestBodyCutShortIsRetriedThreeTimes(t *testing.T) {
	options, calls := scripted(t, func(writer http.ResponseWriter, _ *http.Request) {
		connection, buffered, _ := writer.(http.Hijacker).Hijack()
		_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{")
		_ = buffered.Flush()
		_ = connection.Close()
	})
	_, err := findVulnerabilities(context.Background(), options, one("local"))
	if err == nil || !strings.Contains(err.Error(), "UND_ERR_SOCKET") || calls.Load() != 3 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}

func TestPagedAnswersAreFollowedForThePackagesWithMore(t *testing.T) {
	var batches [][]map[string]any
	var mutex sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if id, detail := strings.CutPrefix(request.URL.Path, "/v1/vulns/"); detail {
			_, _ = io.WriteString(writer, `{"id":`+strconv.Quote(id)+`}`)
			return
		}
		var body struct{ Queries []map[string]any }
		_ = json.NewDecoder(request.Body).Decode(&body)
		mutex.Lock()
		batches = append(batches, body.Queries)
		mutex.Unlock()
		results := []any{}
		for _, query := range body.Queries {
			switch {
			case query["package"].(map[string]any)["name"] != "alpha":
				results = append(results, map[string]any{})
			case query["page_token"] == "page-2":
				results = append(results, map[string]any{"vulns": []any{map[string]any{"id": "EARLY"}, map[string]any{"id": "LATE"}}})
			default:
				results = append(results, map[string]any{"vulns": []any{map[string]any{"id": "EARLY"}}, "next_page_token": "page-2"})
			}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"results": results})
	}))
	defer server.Close()
	found, err := findVulnerabilities(context.Background(), optionsFor(t, map[string]string{"LOADWISE_OSV_URL": server.URL}),
		append(one("alpha"), one("beta")...))
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, record := range found["alpha@1.0.0"] {
		ids = append(ids, record.Str("id"))
	}
	if !slices.Equal(ids, []string{"EARLY", "LATE"}) || len(found) != 1 || len(batches) != 2 || len(batches[1]) != 1 {
		t.Fatalf("ids %v, found %d, batches %v", ids, len(found), batches)
	}
}

func TestRepeatedPackagesAreAskedOnceAndKeepARenamedAdvisory(t *testing.T) {
	options, calls := scripted(t, reply(200, "", `{"results":[{"vulns":[{"id":"OLD-ID"}]}]}`, 0),
		reply(200, "", `{"id":"GHSA-canonical"}`, 0))
	found, err := findVulnerabilities(context.Background(), options, append(one("alpha"), one("alpha")...))
	if err != nil || len(found["alpha@1.0.0"]) != 1 || found["alpha@1.0.0"][0].Str("id") != "GHSA-canonical" || calls.Load() != 2 {
		t.Fatalf("%v %v after %d calls", found, err, calls.Load())
	}
}

func TestEachServiceHasItsOwnCacheAndLifetime(t *testing.T) {
	mock, mirror := &mockOSV{}, &mockOSV{}
	options, first := serve(t, mock)
	_, second := serve(t, mirror)
	environment := map[string]string{"LOADWISE_OSV_URL": first.URL}
	options.Getenv = func(name string) string { return environment[name] }
	options.LookupEnv = func(name string) (string, bool) { value, set := environment[name]; return value, set }
	start := time.Now()
	ask := func(after time.Duration) [2]int {
		options.Now = func() time.Time { return start.Add(after) }
		if _, err := findVulnerabilities(context.Background(), options, one("local")); err != nil {
			t.Fatal(err)
		}
		return [2]int{mock.calls, mirror.calls}
	}
	ask(0)
	environment["LOADWISE_OSV_URL"] = second.URL
	if calls := ask(0); calls != [2]int{1, 1} {
		t.Fatalf("another service used the first one's cache: %v", calls)
	}
	if calls := ask(time.Millisecond); calls != [2]int{1, 1} {
		t.Fatalf("the cache was not used: %v", calls)
	}
	environment["LOADWISE_OSV_CACHE_TTL_SECONDS"] = "1"
	if calls := ask(time.Second); calls != [2]int{1, 2} {
		t.Fatalf("the lifetime was ignored: %v", calls)
	}
}

func writeLegacyCache(t *testing.T, directory string, now time.Time, queries, vulnerabilities string) string {
	t.Helper()
	at := strconv.FormatInt(now.UnixMilli(), 10)
	text := `{"queries":` + strings.ReplaceAll(queries, "NOW", at) +
		`,"vulnerabilities":` + strings.ReplaceAll(vulnerabilities, "NOW", at) + `}`
	file := filepath.Join(directory, legacyCacheFileName)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return text
}

// legacyOptions uses the public origin, which alone reads the old cache; a proxy that refuses keeps the test local.
func legacyOptions(t *testing.T, proxy string) Options {
	options := optionsFor(t, map[string]string{"NODE_USE_ENV_PROXY": "1", "HTTPS_PROXY": proxy})
	start := time.Now()
	options.Now = func() time.Time { return start }
	return options
}

// refusingProxy records that something was asked and answers no tunnel.
func refusingProxy(t *testing.T) (string, *atomic.Int32) {
	asked := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		writer.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	return server.URL, asked
}

func TestOldCacheAnswersNpmOnlyAndIsLeftAlone(t *testing.T) {
	proxy, asked := refusingProxy(t)
	options := legacyOptions(t, proxy)
	written := writeLegacyCache(t, options.CacheDirectory, options.Now(), `{"alpha@1.0.0":{"at":NOW,"ids":["OLD"]}}`,
		`{"OLD":{"at":NOW,"vulnerability":{"id":"OLD","aliases":[],"severity":[],"withdrawn":false,"summary":"old","affected":[]}}}`)
	found, err := findVulnerabilities(context.Background(), options, one("alpha"))
	if err != nil || len(found["alpha@1.0.0"]) != 1 || asked.Load() != 0 {
		t.Fatalf("%v %v after %d requests", found, err, asked.Load())
	}
	if _, err := os.Stat(filepath.Join(options.CacheDirectory, cacheFileName)); err == nil {
		t.Error("a warm lookup wrote a cache")
	}
	cargo := []queried{{name: "alpha", version: "1.0.0", ecosystem: "crates.io"}}
	if _, err := findVulnerabilities(context.Background(), options, cargo); err == nil || asked.Load() == 0 {
		t.Errorf("a Cargo package was answered from the npm cache: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(options.CacheDirectory, legacyCacheFileName)); string(after) != written {
		t.Error("the old cache was changed")
	}
}

func TestMalformedCachedAnswersAreAskedAgain(t *testing.T) {
	for name, entry := range map[string]struct{ queries, vulnerabilities string }{
		"a query id that is not text": {`{"alpha@1.0.0":{"at":NOW,"ids":[null]}}`, `{}`},
		"a summary with the wrong shape": {`{"alpha@1.0.0":{"at":NOW,"ids":["BETA"]}}`,
			`{"BETA":{"at":NOW,"vulnerability":{"id":"BETA","withdrawn":"invalid"}}}`},
	} {
		proxy, asked := refusingProxy(t)
		options := legacyOptions(t, proxy)
		writeLegacyCache(t, options.CacheDirectory, options.Now(), entry.queries, entry.vulnerabilities)
		if _, err := findVulnerabilities(context.Background(), options, one("alpha")); err == nil || asked.Load() == 0 {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
}

func TestEmptyCacheVariableUsesTheUserCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	variable, folders := "XDG_CACHE_HOME", []string{".cache"}
	switch runtime.GOOS {
	case "windows":
		variable, folders = "LOCALAPPDATA", []string{"AppData", "Local"}
	case "darwin":
		folders = []string{"Library", "Caches"}
	}
	fallback := filepath.Join(append(append([]string{home}, folders...), "loadwise")...)
	configured := ""
	getenv := func(name string) string {
		if name == variable {
			return configured
		}
		return ""
	}
	if got := DefaultCacheDirectory(getenv); got != fallback {
		t.Errorf("empty: %s, want %s", got, fallback)
	}
	configured = filepath.Join(home, "configured")
	want := filepath.Join(configured, "loadwise")
	if runtime.GOOS == "darwin" {
		want = fallback
	}
	if got := DefaultCacheDirectory(getenv); got != want {
		t.Errorf("configured: %s, want %s", got, want)
	}
}

const twoNames = "{\n  \"dependencies\": {\n    \"alpha\": \"1\",\n    \"beta\": \"2\"\n  }\n}\n"

func TestManifestLinesStayInsideTheLockfileFolder(t *testing.T) {
	root := project(t, map[string]string{"package.json": twoNames, "local/package.json": twoNames})
	outside := project(t, map[string]string{"package.json": twoNames})
	file := filepath.Join(root, "package.json")
	alpha := []declaration{{directory: root, name: "alpha"}}
	beta := []declaration{{directory: root, name: "beta"}}
	locate := manifestLocator(root)
	if place, ok := locate(alpha); !ok || place != (manifestPlace{file, 3}) {
		t.Fatalf("alpha %v %v", place, ok)
	}
	if err := os.WriteFile(file, []byte("\n"+twoNames), 0o600); err != nil {
		t.Fatal(err)
	}
	if place, _ := locate(beta); place.line != 4 {
		t.Errorf("a scan read its manifest twice: line %d", place.line)
	}
	if place, _ := manifestLocator(root)(beta); place.line != 5 {
		t.Errorf("a later scan kept old lines: %d", place.line)
	}
	external := declaration{directory: outside, name: "alpha"}
	if place, ok := manifestLocator(root)([]declaration{external}); ok {
		t.Errorf("read a manifest outside the lockfile's folder: %v", place)
	}
	inside := declaration{directory: filepath.Join(root, "local"), name: "alpha"}
	if place, ok := manifestLocator(root)([]declaration{external, inside}); !ok ||
		place.file != filepath.Join(root, "local", "package.json") {
		t.Errorf("inside %v %v", place, ok)
	}
}
