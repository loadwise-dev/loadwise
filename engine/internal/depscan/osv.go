package depscan

// Looks up pinned versions through the OSV API. Only package identities and versions leave the machine. Answers are
// cached for a day so a repeated run makes no requests.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	maxBatchSize      = 1000
	maxBatchPages     = 100
	detailConcurrency = 8
	maxAttempts       = 3
	retryBackoff      = 250 * time.Millisecond
	// Node bounds an answer only by the longest string it can hold.
	maxAnswerBytes = 64 << 20
)

// requestTimeout bounds one request, and all the retries of a lookup together. A variable so that tests can shorten it.
var requestTimeout = 30 * time.Second

var retryStatuses = []int{429, 500, 502, 503, 504}

var redirectStatuses = []int{301, 302, 303, 307, 308}

var retryNetworkCodes = []string{"ECONNRESET", "ETIMEDOUT", "EAI_AGAIN", "EPIPE", "UND_ERR_CONNECT_TIMEOUT",
	"UND_ERR_HEADERS_TIMEOUT", "UND_ERR_BODY_TIMEOUT", "UND_ERR_SOCKET"}

const timeoutDetail = "The operation was aborted due to timeout"

func unexpectedAnswer(address string) error {
	return errors.New("The OSV vulnerability database returned an unexpected answer for " + address + ". Retry later.")
}

func unreachable(detail string) error {
	return errors.New("Could not reach the OSV vulnerability database (" + detail + "). Check the network connection and retry.")
}

// retryBudget lets concurrent requests spend the same elapsed time when their retries overlap.
type retryBudget struct {
	mutex     sync.Mutex
	remaining time.Duration
	active    int
	window    *retryWindow
}

type retryWindow struct {
	context  context.Context
	cancel   context.CancelFunc
	deadline time.Time
}

func (budget *retryBudget) enter(parent context.Context) *retryWindow {
	budget.mutex.Lock()
	defer budget.mutex.Unlock()
	if budget.window == nil {
		deadline := time.Now().Add(budget.remaining)
		bounded, cancel := context.WithDeadline(parent, deadline)
		budget.window = &retryWindow{bounded, cancel, deadline}
	}
	budget.active++
	return budget.window
}

func (budget *retryBudget) leave() {
	budget.mutex.Lock()
	defer budget.mutex.Unlock()
	budget.active--
	if budget.active == 0 && budget.window != nil {
		budget.remaining = max(0, time.Until(budget.window.deadline))
		budget.window.cancel()
		budget.window = nil
	}
}

type osvService struct {
	origin  string
	client  *http.Client
	retries retryBudget
}

type answer struct {
	status int
	header string
	body   jsv.Value
}

func (answer answer) ok() bool { return answer.status >= 200 && answer.status < 300 }

// attempt sends one request. retryable is a failure that a second attempt may not meet.
func (service *osvService) attempt(ctx context.Context, method, address, body string) (result answer, retryable, err error) {
	detail := func(failure error) (answer, error, error) {
		code := networkErrorCode(failure)
		text := code
		switch {
		case ctx.Err() != nil:
			text = timeoutDetail
		case text == "":
			text = "fetch failed"
		}
		problem := unreachable(text)
		if ctx.Err() != nil || !slices.Contains(retryNetworkCodes, code) {
			return answer{}, nil, problem
		}
		return answer{}, problem, nil
	}
	if ctx.Err() != nil {
		return answer{}, nil, unreachable(timeoutDetail)
	}
	var sent io.Reader
	if method == http.MethodPost {
		sent = strings.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, sent)
	if err != nil {
		return detail(err)
	}
	request.Header.Set("User-Agent", "loadwise")
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := service.client.Do(request)
	if err != nil {
		return detail(err)
	}
	defer response.Body.Close()
	if slices.Contains(redirectStatuses, response.StatusCode) {
		return detail(errors.New("unexpected redirect"))
	}
	result = answer{status: response.StatusCode, header: strings.Join(response.Header.Values("Retry-After"), ", ")}
	if !result.ok() {
		return result, nil, nil
	}
	var content bytes.Buffer
	// The connection can drop after the headers arrive while the body is still streaming.
	if _, err := content.ReadFrom(io.LimitReader(response.Body, maxAnswerBytes+1)); err != nil {
		return detail(err)
	}
	if content.Len() > maxAnswerBytes {
		return answer{}, nil, unexpectedAnswer(address)
	}
	result.body, err = jsv.Parse(strings.TrimPrefix(system.DecodeUTF8(content.Bytes()), "\uFEFF"))
	if err != nil {
		return answer{}, nil, unexpectedAnswer(address)
	}
	return result, nil, nil
}

var retryAfterSeconds = regexp.MustCompile(`^\d+$`)

func retryDelay(header string, attempt int) time.Duration {
	header = jskit.Trim(header)
	if retryAfterSeconds.MatchString(header) {
		seconds, err := strconv.ParseInt(header, 10, 64)
		if err != nil || seconds > int64(math.MaxInt32) {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(seconds) * time.Second
	}
	if header != "" {
		at, err := http.ParseTime(header)
		if err != nil {
			at, err = time.Parse(time.RFC3339, header)
		}
		if err == nil {
			return max(0, time.Until(at))
		}
	}
	return retryBackoff << attempt
}

func confirmedBody(body jsv.Value, isBody func(jsv.Value) bool, address string) (jsv.Value, error) {
	if !isBody(body) {
		return nil, unexpectedAnswer(address)
	}
	return body, nil
}

// request answers the body of a successful request whose shape the guard confirms.
func (service *osvService) request(parent context.Context, method, path, body string, isBody func(jsv.Value) bool) (jsv.Value, error) {
	address := service.origin + path
	ctx, cancel := context.WithTimeout(parent, requestTimeout)
	defer cancel()
	var window *retryWindow
	defer func() {
		if window != nil {
			service.retries.leave()
		}
	}()
	for attempt := 0; ; attempt++ {
		result, failure, err := service.attempt(ctx, method, address, body)
		if err != nil {
			return nil, err
		}
		if failure == nil {
			if result.ok() {
				return confirmedBody(result.body, isBody, address)
			}
			failure = fmt.Errorf("The OSV vulnerability database answered HTTP %d for %s.", result.status, address)
			if !slices.Contains(retryStatuses, result.status) {
				return nil, failure
			}
		}
		if attempt+1 >= maxAttempts {
			return nil, failure
		}
		if window == nil {
			window = service.retries.enter(parent)
		}
		ctx = window.context
		wait := retryDelay(result.header, attempt)
		if ctx.Err() != nil || wait >= time.Until(window.deadline) {
			return nil, failure
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, failure
			}
		}
	}
}

func isBatchResult(value jsv.Value) bool {
	record, ok := value.(*jsv.Object)
	if !ok {
		return false
	}
	if record.Has("vulns") {
		items, isList := record.Array("vulns")
		if !isList || slices.ContainsFunc(items, func(item any) bool { return !hasStringID(item) }) {
			return false
		}
	}
	if record.Has("next_page_token") {
		_, isText := record.String("next_page_token")
		return isText
	}
	return true
}

func hasStringID(value jsv.Value) bool {
	record, ok := value.(*jsv.Object)
	if !ok {
		return false
	}
	_, ok = record.String("id")
	return ok
}

func isBatchBody(value jsv.Value) bool {
	record, ok := value.(*jsv.Object)
	if !ok {
		return false
	}
	if !record.Has("results") {
		return true
	}
	items, isList := record.Array("results")
	return isList && !slices.ContainsFunc(items, func(item any) bool { return !isBatchResult(item) })
}

// queried is one package@version of a batch query.
type queried struct {
	name, version jsv.Value
	ecosystem     string
}

type pendingQuery struct {
	index int
	query *jsv.Object
}

// queryBatch answers the advisory ids of each package. Only the queries with more pages are asked again.
func (service *osvService) queryBatch(ctx context.Context, packages []queried) ([][]any, error) {
	ids := make([][]any, len(packages))
	pending := make([]pendingQuery, len(packages))
	for index, entry := range packages {
		ids[index] = []any{}
		identity := jsv.NewObject(jsv.Member{Key: "name", Value: entry.name}, jsv.Member{Key: "ecosystem", Value: entry.ecosystem})
		query := jsv.NewObject(jsv.Member{Key: "package", Value: identity}, jsv.Member{Key: "version", Value: entry.version})
		pending[index] = pendingQuery{index, query}
	}
	for page := 0; len(pending) > 0; page++ {
		if page == maxBatchPages {
			return nil, errors.New("The OSV vulnerability database kept paging the batch query. Retry later.")
		}
		queries := make([]any, len(pending))
		for index, entry := range pending {
			queries[index] = entry.query
		}
		body := jsv.MustStringify(jsv.NewObject(jsv.Member{Key: "queries", Value: queries}), 0)
		answered, err := service.request(ctx, http.MethodPost, "/v1/querybatch", body, isBatchBody)
		if err != nil {
			return nil, err
		}
		results, isList := answered.(*jsv.Object).Array("results")
		if !isList || len(results) != len(queries) {
			return nil, errors.New("The OSV vulnerability database returned an unexpected answer to the batch query.")
		}
		var next []pendingQuery
		for position, item := range results {
			result := item.(*jsv.Object)
			entry := pending[position]
			found, _ := result.Array("vulns")
			for _, vulnerability := range found {
				ids[entry.index] = append(ids[entry.index], vulnerability.(*jsv.Object).Str("id"))
			}
			if token := result.Str("next_page_token"); token != "" {
				query := entry.query.Clone()
				query.Set("page_token", token)
				next = append(next, pendingQuery{entry.index, query})
			}
		}
		pending = next
	}
	return ids, nil
}

// nullish is JavaScript's `value ?? fallback`.
func nullish(record *jsv.Object, key string, fallback jsv.Value) jsv.Value {
	if value := record.Get(key); !jsv.Nullish(value) {
		return value
	}
	return fallback
}

// summarize keeps what the report needs, so the cache stays small.
func summarize(record *jsv.Object) (*jsv.Object, error) {
	summary := jsv.NewObject()
	summary.Set("id", record.Str("id"))
	summary.Set("aliases", nullish(record, "aliases", []any{}))
	summary.Set("summary", nullish(record, "summary", ""))
	summary.Set("withdrawn", jsv.Truthy(record.Get("withdrawn")))
	summary.Set("severity", nullish(record, "severity", []any{}))
	if specific := record.Object("database_specific"); specific != nil && specific.Has("severity") {
		summary.Set("databaseSeverity", specific.Get("severity"))
	}
	items, isList := nullish(record, "affected", []any{}).([]any)
	if !isList {
		return nil, errors.New("(vulnerability.affected ?? []).flatMap is not a function")
	}
	affected := []any{}
	for _, item := range items {
		if item == nil {
			return nil, errors.New("Cannot destructure property 'package' of 'object null' as it is null.")
		}
		entry, _ := item.(*jsv.Object)
		if entry == nil || entry.Object("package") == nil {
			continue
		}
		identity := entry.Object("package")
		ecosystem, _ := identity.String("ecosystem")
		if ecosystem != "npm" && ecosystem != "crates.io" {
			continue
		}
		kept := jsv.NewObject()
		if identity.Has("name") {
			kept.Set("name", identity.Get("name"))
		}
		if ecosystem == "crates.io" {
			kept.Set("ecosystem", "crates.io")
		}
		for _, name := range []string{"ranges", "versions"} {
			if entry.Has(name) {
				kept.Set(name, entry.Get(name))
			} else {
				kept.Set(name, []any{})
			}
		}
		affected = append(affected, kept)
	}
	summary.Set("affected", affected)
	return summary, nil
}

type fetched struct {
	id     string
	record *jsv.Object
}

// fetchRecords asks for the advisory records, several at a time; the first failure ends the others.
func (service *osvService) fetchRecords(parent context.Context, ids []string) ([]fetched, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var (
		mutex   sync.Mutex
		group   sync.WaitGroup
		records []fetched
		failure error
	)
	pending := slices.Clone(ids)
	next := func() (string, bool) {
		mutex.Lock()
		defer mutex.Unlock()
		if len(pending) == 0 || failure != nil {
			return "", false
		}
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		return id, true
	}
	for range min(detailConcurrency, len(ids)) {
		group.Go(func() {
			for id, more := next(); more; id, more = next() {
				var record *jsv.Object
				body, err := service.request(ctx, http.MethodGet, "/v1/vulns/"+jskit.EncodeURIComponent(id), "", hasStringID)
				if err == nil {
					record, err = summarize(body.(*jsv.Object))
				}
				mutex.Lock()
				if err == nil {
					records = append(records, fetched{id, record})
				} else if failure == nil {
					failure = err
					cancel()
				}
				mutex.Unlock()
			}
		})
	}
	group.Wait()
	return records, failure
}

// packageKey keeps the npm cache format for existing users.
func packageKey(name, version jsv.Value, ecosystem string) string {
	identity := finish.JSString(name) + "@" + finish.JSString(version)
	if ecosystem == "npm" {
		return identity
	}
	return ecosystem + ":" + identity
}

func (entry queried) key() string { return packageKey(entry.name, entry.version, entry.ecosystem) }

// findVulnerabilities resolves the packages to their advisory records, by package key.
func findVulnerabilities(ctx context.Context, options Options, packages []queried) (map[string][]*jsv.Object, error) {
	origin, loopback, err := configuredService(options.Getenv)
	if err != nil {
		return nil, err
	}
	if _, err := url.Parse(origin); err != nil {
		return nil, errInvalidOrigin
	}
	lifetime, err := cacheLifetime(options.LookupEnv)
	if err != nil {
		return nil, err
	}
	now := float64(options.now().UnixMilli())
	directory := options.CacheDirectory
	if directory == "" && !loopback {
		directory = DefaultCacheDirectory(options.Getenv)
	}
	cacheFile, legacyFile := "", ""
	if lifetime != 0 && directory != "" {
		cacheFile = filepath.Join(directory, cacheName(origin))
		if origin == osvOrigin {
			legacyFile = filepath.Join(directory, legacyCacheFileName)
		}
	}
	cache := readCache(cacheFile, now, lifetime)
	legacy := sync.OnceValue(func() *osvCache { return readCache(legacyFile, now, lifetime) })
	service := &osvService{origin: origin, client: newHTTPClient(options.Getenv), retries: retryBudget{remaining: requestTimeout}}
	defer service.client.CloseIdleConnections()
	var uncached []queried
	seen := map[string]bool{}
	for _, entry := range packages {
		key := entry.key()
		if cache.queries.Has(key) || seen[key] {
			continue
		}
		if entry.ecosystem == "npm" && legacy().queries.Has(key) {
			cache.queries.Set(key, legacy().queries.Get(key))
			continue
		}
		seen[key] = true
		uncached = append(uncached, entry)
	}
	for batch := range slices.Chunk(uncached, maxBatchSize) {
		ids, err := service.queryBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		for index, entry := range batch {
			cache.queries.Set(entry.key(), jsv.NewObject(jsv.Member{Key: "at", Value: now}, jsv.Member{Key: "ids", Value: ids[index]}))
		}
	}
	idsOf := func(key string) []string {
		items, _ := cache.queries.Object(key).Array("ids")
		var ids []string
		for _, item := range items {
			if id := item.(string); !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		return ids
	}
	// Legacy summaries contain only npm records. They are never written into the ecosystem-aware cache.
	var missing []string
	wanted := map[string]bool{}
	legacyDetails := map[string]*jsv.Object{}
	for _, entry := range packages {
		for _, id := range idsOf(entry.key()) {
			if cache.vulnerabilities.Has(id) {
				continue
			}
			if entry.ecosystem == "npm" && legacy().vulnerabilities.Has(id) {
				legacyDetails[id] = legacy().vulnerabilities.Object(id)
			} else if !wanted[id] {
				wanted[id] = true
				missing = append(missing, id)
			}
		}
	}
	records, err := service.fetchRecords(ctx, missing)
	if err != nil {
		return nil, err
	}
	for _, found := range records {
		entry := jsv.NewObject(jsv.Member{Key: "at", Value: now}, jsv.Member{Key: "vulnerability", Value: found.record})
		cache.vulnerabilities.Set(found.id, entry)
		cache.vulnerabilities.Set(found.record.Str("id"), entry)
	}
	if cacheFile != "" && (len(uncached) > 0 || len(missing) > 0) {
		writeCache(cacheFile, cache)
	}
	result := map[string][]*jsv.Object{}
	for _, entry := range packages {
		var found []*jsv.Object
		for _, id := range idsOf(entry.key()) {
			stored := cache.vulnerabilities.Object(id)
			if stored == nil {
				stored = legacyDetails[id]
			}
			if stored == nil {
				continue
			}
			if record := stored.Object("vulnerability"); record != nil && !jsv.Truthy(record.Get("withdrawn")) {
				found = append(found, record)
			}
		}
		if len(found) > 0 {
			result[entry.key()] = found
		}
	}
	return result, nil
}
