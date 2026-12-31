package agentcmd

// The three tools of review-mcp.ts: saved reports, fresh checks and their pages.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	pageLength          = 12000
	defaultRuleLimit    = 10
	maximumRuleLimit    = 25
	summaryRuleBudget   = 3000
	inboxFailureMessage = "Could not read the private Loadwise inbox for this project."
)

var (
	checkerNames = []string{"performance", "reliability", "maintainability", "security", "accessibility"}
	checkerFlags = map[string]string{"performance": "perf", "reliability": "rel", "maintainability": "maint",
		"security": "sec", "accessibility": "a11y"}
	impactNames   = []string{"low", "medium", "high", "critical"}
	checkArgNames = []string{"discardReportId", "minImpact", "limit", "checkers", "uncommitted", "staged", "changedSince", "workspace"}
)

// scopeError is a mistake in what the caller asked, whose message it may see.
type scopeError string

func (failure scopeError) Error() string { return string(failure) }

type inboxError struct{ error }

func (server *mcpServer) callTool(ctx context.Context, name string, params *jsv.Object) (result *jsv.Object) {
	args := object()
	if params.Has("arguments") {
		var ok bool
		if args, ok = params.Get("arguments").(*jsv.Object); !ok {
			return toolText(true, "Expected an object of arguments.")
		}
	}
	defer func() {
		if panicked := recover(); panicked != nil {
			server.log(fmt.Sprint(panicked))
			result = toolText(true, "Loadwise tool failed. See the server log for details.")
		}
	}()
	var err error
	switch name {
	case checkName:
		result, err = server.freshReport(ctx, args)
	case listName:
		result, err = server.listReports(args)
	default:
		result, err = server.readReport(args)
	}
	var inbox inboxError
	switch {
	case err == nil:
		return result
	case ctx.Err() != nil:
		return nil
	case errors.As(err, &inbox):
		return toolText(true, inboxFailureMessage)
	}
	// Unexpected errors can include local paths and project text. Keep the details in the host log.
	server.log(err.Error())
	return toolText(true, "Loadwise tool failed. See the server log for details.")
}

func (server *mcpServer) listReports(args *jsv.Object) (*jsv.Object, error) {
	if args.Len() > 0 {
		return toolText(true, "This tool takes no arguments."), nil
	}
	files, err := pendingReviews(server.directory)
	if err != nil {
		return nil, inboxError{err}
	}
	slices.Reverse(files)
	reports := []any{}
	for _, file := range files {
		reports = append(reports, object(member("id", filepath.Base(filepath.Dir(file)))))
	}
	return toolText(false, jsv.MustStringify(object(member("reports", reports)), 0)), nil
}

// readPendingReview is the report saved as id in an inbox of the project, or nil.
func readPendingReview(directory, id string) (jsv.Value, error) {
	if !receiptIDPattern.MatchString(id) {
		return nil, nil
	}
	project, err := fixhistory.RealPath(directory)
	if err != nil {
		return nil, err
	}
	inboxes, err := fixhistory.Existing(project, fixhistory.PendingSuffix)
	if err != nil {
		return nil, err
	}
	for _, inbox := range inboxes {
		event, err := readReceiptEvent(inbox, id)
		if err != nil && !ignorable(err) {
			return nil, err
		}
		if event != nil {
			return event, nil
		}
	}
	return nil, nil
}

func readReceiptEvent(inbox fixhistory.Storage, id string) (jsv.Value, error) {
	receipt, err := pendingReceipt(inbox, id)
	if err != nil || receipt == "" {
		return nil, err
	}
	info, err := observed.Lstat(receipt)
	if err != nil {
		return nil, err
	}
	content, err := readSame(receipt, info)
	if err != nil || content == nil || len(content) > maxReportBytes {
		return nil, err
	}
	event, err := jsv.Parse(system.DecodeUTF8(content))
	if err != nil {
		return nil, nil
	}
	// The report is checked again, as these are the bytes returned.
	reportDirectory, ok := reviewDirectory(event)
	if !ok {
		return nil, nil
	}
	real, err := fixhistory.RealPath(reportDirectory)
	if err != nil || !slices.Contains(fixhistory.HistoryCandidates(fixhistory.FindProjectRoot(real)), inbox.Root) {
		return nil, err
	}
	return event, nil
}

// safeInteger reads a JavaScript safe integer.
func safeInteger(value jsv.Value) (int, bool) {
	number, ok := value.(float64)
	if !ok || number != math.Trunc(number) || math.Abs(number) > maxSafeInteger {
		return 0, false
	}
	return int(number), true
}

func (server *mcpServer) readReport(args *jsv.Object) (*jsv.Object, error) {
	id, ok := args.Get("id").(string)
	if !ok || slices.ContainsFunc(args.Keys(), func(key string) bool { return key != "id" && key != "offset" }) {
		return toolText(true, "Supply a report id and an optional offset."), nil
	}
	offset := 0
	if args.Has("offset") {
		if offset, ok = safeInteger(args.Get("offset")); !ok || offset < 0 {
			return toolText(true, "Invalid report offset."), nil
		}
	}
	paged := args.Has("offset")
	if server.scan != nil && id == server.scan.id {
		return reportPage(server.scan.document, id, paged, offset, server.scan), nil
	}
	var document []uint16
	if paged && server.saved != nil && id == server.saved.id {
		document = server.saved.document
	}
	if document == nil {
		event, err := readPendingReview(server.directory, id)
		if err != nil {
			return nil, inboxError{err}
		}
		if event == nil {
			return toolText(true, "Report unavailable in this project."), nil
		}
		document = utf16.Encode([]rune(jsv.MustStringify(event, 0)))
	}
	// Keep at most the report being paged, so each page doesn't reread and serialize the whole file.
	page := reportPage(document, id, paged, offset, nil)
	if page.Get("isError") == false {
		server.saved = nil
		if offset+pageLength < len(document) {
			server.saved = &savedPages{id, document}
		}
	}
	return page, nil
}

func reportPage(document []uint16, id string, paged bool, offset int, scan *scanPages) *jsv.Object {
	if offset >= len(document) {
		return toolText(true, "Offset exceeds the report length.")
	}
	if len(document) <= pageLength && !paged {
		return toolText(false, string(utf16.Decode(document)))
	}
	if first := document[offset]; first >= 0xdc00 && first <= 0xdfff {
		return toolText(true, "Offset splits a UTF-16 surrogate pair. Use nextOffset from the previous page.")
	}
	end := min(offset+pageLength, len(document))
	if end < len(document) && end > offset {
		if last := document[end-1]; last >= 0xd800 && last <= 0xdbff {
			if end-1 > offset {
				end--
			} else {
				end = min(end+1, len(document))
			}
		}
	}
	// Retries cannot move the cursor backwards. A jump to the last page leaves any gap unread.
	if scan != nil && offset <= scan.readThrough {
		scan.readThrough = max(scan.readThrough, end)
	}
	var next any
	if end < len(document) {
		next = float64(end)
	}
	return toolText(false, jsv.MustStringify(object(member("id", id), member("offset", float64(offset)),
		member("nextOffset", next), member("totalLength", float64(len(document))),
		member("text", string(utf16.Decode(document[offset:end])))), 0))
}

func (server *mcpServer) freshReport(ctx context.Context, args *jsv.Object) (*jsv.Object, error) {
	result, err := server.scanAndReport(ctx, args)
	var scope scopeError
	if errors.As(err, &scope) {
		return toolText(true, "Loadwise check failed: "+string(scope)), nil
	}
	return result, err
}

func (server *mcpServer) scanAndReport(ctx context.Context, args *jsv.Object) (*jsv.Object, error) {
	previous := server.scan
	if args.Has("discardReportId") && (previous == nil || args.Get("discardReportId") != previous.id) {
		return nil, scopeError("discardReportId must match the current scan id.")
	}
	if previous != nil && previous.readThrough < len(previous.document) && !args.Has("discardReportId") {
		return nil, scopeError(fmt.Sprintf("Unread pages remain. Call loadwise_read_report with id \"%s\" and offset %d, then follow nextOffset until null.",
			previous.id, previous.readThrough))
	}
	limit := defaultRuleLimit
	if args.Has("limit") {
		var ok bool
		if limit, ok = safeInteger(args.Get("limit")); !ok || limit < 1 || limit > maximumRuleLimit {
			return nil, scopeError("limit must be an integer between 1 and " + strconv.Itoa(maximumRuleLimit) + ".")
		}
	}
	flags, err := scanFlags(server.directory, args)
	if err != nil {
		return nil, err
	}
	event, err := server.scanProject(ctx, flags)
	if err != nil {
		return nil, err
	}
	id, err := randomUUID()
	if err != nil {
		return nil, err
	}
	scan := &scanPages{id: id, document: utf16.Encode([]rune(jsv.MustStringify(event.value(server.directory), 0)))}
	result := reportPage(scan.document, id, false, 0, scan)
	content, _ := result.Array("content")
	content = append(content, textContent(reviewGuidance))
	paged := len(scan.document) > pageLength
	if paged {
		content = append(content, textContent(reportSummary(event, limit)))
	}
	result.Set("content", content)
	server.scan = nil
	if paged {
		server.scan = scan
	}
	return result, nil
}

func randomUUID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]), nil
}

func scanFlags(directory string, args *jsv.Object) ([]string, error) {
	flags, err := checkerArguments(args)
	if err != nil {
		return nil, err
	}
	scope, err := gitScopeArguments(args)
	if err != nil {
		return nil, err
	}
	workspaces, err := workspaceArguments(directory, args)
	if err != nil {
		return nil, err
	}
	return slices.Concat(flags, scope, workspaces), nil
}

// distinctStrings is a non-empty array of distinct strings that all pass accepted.
func distinctStrings(value jsv.Value, accepted func(string) bool) ([]string, bool) {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	values := []string{}
	for _, item := range list {
		text, ok := item.(string)
		if !ok || !accepted(text) || seen[text] {
			return nil, false
		}
		seen[text] = true
		values = append(values, text)
	}
	return values, true
}

func checkerArguments(args *jsv.Object) ([]string, error) {
	if slices.ContainsFunc(args.Keys(), func(key string) bool { return !slices.Contains(checkArgNames, key) }) {
		return nil, scopeError("Only checkers, minImpact, limit, uncommitted, staged, changedSince, workspace and discardReportId may be supplied.")
	}
	flags := []string{}
	if args.Has("checkers") {
		names, ok := distinctStrings(args.Get("checkers"), func(name string) bool { return checkerFlags[name] != "" })
		if !ok {
			return nil, scopeError("Select one or more distinct checker names: performance, reliability, maintainability, security, accessibility.")
		}
		for index, name := range names {
			names[index] = checkerFlags[name]
		}
		flags = append(flags, "--only", strings.Join(names, ","))
	}
	if args.Has("minImpact") {
		impact, ok := args.Get("minImpact").(string)
		if !ok || !slices.Contains(impactNames, impact) {
			return nil, scopeError("minImpact must be one of " + strings.Join(impactNames, ", ") + ".")
		}
		flags = append(flags, "--min-impact", impact)
	}
	return flags, nil
}

func gitScopeArguments(args *jsv.Object) ([]string, error) {
	chosen := 0
	flags := map[string]bool{}
	for _, name := range []string{"uncommitted", "staged"} {
		if !args.Has(name) {
			continue
		}
		value, ok := args.Get(name).(bool)
		if !ok {
			return nil, scopeError("uncommitted and staged must be booleans.")
		}
		if value {
			flags[name], chosen = true, chosen+1
		}
	}
	ref := ""
	if args.Has("changedSince") {
		given, _ := args.Get("changedSince").(string)
		ref = jskit.Trim(given)
		if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsRune(ref, 0) {
			return nil, scopeError("changedSince must be a nonempty Git ref.")
		}
		chosen++
	}
	switch {
	case chosen > 1:
		return nil, scopeError("Choose one of uncommitted, staged or changedSince.")
	case flags["uncommitted"]:
		return []string{"--uncommitted"}, nil
	case flags["staged"]:
		return []string{"--staged"}, nil
	case ref != "":
		return []string{"--changed-since", ref}, nil
	}
	return nil, nil
}

func workspaceArguments(directory string, args *jsv.Object) ([]string, error) {
	if !args.Has("workspace") {
		return nil, nil
	}
	selectors, ok := distinctStrings(args.Get("workspace"), func(value string) bool {
		return jskit.Trim(value) != "" && !strings.ContainsRune(value, 0)
	})
	if !ok {
		return nil, scopeError("workspace must contain one or more distinct package names or paths.")
	}
	root, err := observed.Realpath(directory)
	if err != nil {
		return nil, err
	}
	folders, err := workspace.SelectedDirectories(root, selectors)
	if err != nil {
		message := err.Error()
		if message == "Workspace packages must stay within the configured project." ||
			strings.HasPrefix(message, "--workspace ") && strings.Contains(message, " matches no workspace package.") {
			return nil, scopeError(message)
		}
		return nil, usageFailure(message, directory)
	}
	flags := []string{}
	for _, folder := range folders {
		flags = append(flags, text.OptionArguments("--workspace", filepath.Join(root, filepath.FromSlash(folder)))...)
	}
	return flags, nil
}

// scanEvent is the outcome of one scan, as saved reports hold it.
type scanEvent struct {
	exitCode int
	notes    string
	report   jsv.Value
}

func (event scanEvent) value(directory string) *jsv.Object {
	return object(member("version", float64(1)), member("command", "check"), member("directory", directory),
		member("exitCode", float64(event.exitCode)), member("notes", event.notes), member("report", event.report))
}

func (server *mcpServer) scanProject(ctx context.Context, flags []string) (scanEvent, error) {
	server.scans.Add(1)
	if server.settle != nil {
		server.settle()
	}
	result, err := server.scanner(ctx, server.directory, flags)
	server.scans.Done()
	if err != nil {
		return scanEvent{}, err
	}
	if ctx.Err() != nil {
		return scanEvent{}, ctx.Err()
	}
	if result.overflowed {
		return scanEvent{}, scopeError("Report too large for MCP. Run loadwise check --json with the same scope directly to a file and verify the full report with loadwise agent verify.")
	}
	if jskit.Trim(result.stdout) == "" {
		message := jskit.Trim(result.stderr)
		if message == "" {
			return scanEvent{}, errors.New("The scanner produced no report.")
		}
		if result.code == failureCode {
			return scanEvent{}, usageFailure(message, server.directory)
		}
		return scanEvent{}, errors.New(message)
	}
	report, err := jsv.Parse(result.stdout)
	if err != nil {
		return scanEvent{}, err
	}
	return scanEvent{result.code, jskit.Trim(result.stderr), report}, nil
}

// reportSummary counts what a paged report holds.
func reportSummary(event scanEvent, limit int) string {
	checks, ok := event.report.(*jsv.Object)
	if !ok {
		checks = object()
	}
	byChecker, byImpact := object(), object()
	rules := object()
	for _, checker := range checkerNames {
		result := checks.Object(checker)
		if result == nil {
			continue
		}
		findings, ok := result.Array("findings")
		if !ok {
			continue
		}
		byChecker.Set(checker, float64(len(findings)))
		for _, item := range findings {
			finding, ok := item.(*jsv.Object)
			if !ok {
				continue
			}
			impact := finding.Str("impactLevel")
			if !slices.Contains(impactNames, impact) {
				impact = "unknown"
			}
			count, _ := byImpact.Number(impact)
			byImpact.Set(impact, count+1)
			if rule, ok := finding.Get("ruleId").(string); ok {
				count, _ := rules.Number(rule)
				rules.Set(rule, count+1)
			}
		}
	}
	summary := object(member("exitCode", float64(event.exitCode)), member("byChecker", byChecker))
	addCoverage(summary, checks)
	summary.Set("byImpact", byImpact)
	summary.Set("distinctRules", float64(rules.Len()))
	summary.Set("topRules", topRules(rules, limit))
	return jsv.MustStringify(summary, 0)
}

func topRules(rules *jsv.Object, limit int) []any {
	members := slices.Clone(rules.Members())
	slices.SortStableFunc(members, func(left, right jsv.Member) int {
		return int(right.Value.(float64) - left.Value.(float64))
	})
	top := []any{}
	remaining := summaryRuleBudget
	for _, rule := range members {
		if len(top) == limit {
			break
		}
		length := len(utf16.Encode([]rune(jsv.Quote(rule.Key))))
		if length > remaining {
			continue
		}
		remaining -= length
		top = append(top, object(member("ruleId", rule.Key), member("count", rule.Value)))
	}
	return top
}

// addCoverage names the checkers that did not finish. A missing checker may be outside the requested scope; an
// explicit null and skipped files are not a clean scan.
func addCoverage(summary, checks *jsv.Object) {
	coverage := checks.Object("_coverage")
	incomplete, notApplicable := []any{}, []any{}
	for _, checker := range checkerNames {
		status := ""
		if coverage != nil && coverage.Object(checker) != nil {
			status = coverage.Object(checker).Str("status")
		}
		skippedFiles := false
		if result := checks.Object(checker); result != nil {
			switch skipped := result.Get("skippedFiles").(type) {
			case []any:
				skippedFiles = len(skipped) > 0
			case float64:
				skippedFiles = skipped > 0
			}
		}
		isNull := checks.Has(checker) && checks.Get(checker) == nil
		switch {
		case status == "not-applicable":
			notApplicable = append(notApplicable, checker)
		case isNull || status == "incomplete" || skippedFiles:
			incomplete = append(incomplete, checker)
		}
	}
	if len(incomplete) > 0 {
		summary.Set("incompleteCheckers", incomplete)
	}
	if len(notApplicable) > 0 {
		summary.Set("notApplicableCheckers", notApplicable)
	}
}
