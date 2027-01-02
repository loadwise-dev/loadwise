// Package polyglotcli runs `loadwise perf polyglot`, `rel polyglot` and `sec polyglot`: an ast-grep scan of the named
// non-JavaScript files and folders with the rules under the package's polyglot folder, and its report.
package polyglotcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	sharedExtensions      = []string{".py", ".go", ".java", ".cs", ".rs"}
	performanceExtensions = append(slices.Clone(sharedExtensions), ".php", ".rb")
	reliabilityExtensions = append(slices.Clone(sharedExtensions), ".kt", ".kts")
)

const excludedDirectories = "!**/{node_modules,dist,build,coverage,.next,.nuxt,.venv,venv,__pycache__,.cache,.turbo,target,vendor,.worktrees}"

var excludedDirectoryNames = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true, "coverage": true, ".next": true, ".nuxt": true,
	".venv": true, "venv": true, "__pycache__": true, ".cache": true, ".turbo": true, "target": true, "vendor": true,
	".worktrees": true,
}

var skipOnlyParseErrors = map[string]bool{
	"polyglot-parse-error-kotlin": true, "polyglot-parse-error-php": true, "polyglot-parse-error-ruby": true,
}

// The advisories a reliability scan turns off unless they can be shown, with why one is only worth a review.
var requestBudgetRules = []string{"go-http-call-without-deadline", "python-requests-without-timeout"}

var requestBudgetReviewReasons = map[string]string{
	"go-http-call-without-deadline":   "The caller or transport may provide its own timeout policy.",
	"python-requests-without-timeout": "The caller may provide a timeout or streaming policy.",
}

const (
	rubyModelEvidenceRule = "ruby-active-record-model-evidence"
	rubyLookupRule        = "ruby-active-record-query-in-loop"

	unavailableReason = "The optional ast-grep binary is unavailable. Run npm install --include=optional in the project " +
		"that provides Loadwise."
	tooManyExclusionsReason = "Configured exclusions exceed the ast-grep command-line limit."

	windowsInvalidName = 123
)

// Finding is one polyglot finding; Line and Column count from 1.
type Finding struct {
	File             string
	Line             int
	Column           int
	RuleID           string
	Message          string
	ContextualReason string
}

// SkippedFile is a file, or a folder, the scan did not cover.
type SkippedFile struct{ File, Reason string }

// Scan is what one scan found.
type Scan struct {
	ScannedFiles int
	SkippedFiles []SkippedFile
	Findings     []Finding
}

// ScanRequest is one scan of named files and folders.
type ScanRequest struct {
	Env         *finish.Env
	PackageRoot string
	// Config is the sgconfig.yml whose rules run.
	Config string
	Paths  []string
	// IsIgnored is the config's ignore list; nil scans everything.
	IsIgnored     func(file string, subtree bool) bool
	DisabledRules []string
	// Extensions are the file types read, in the order the errors name them; nil means the shared ones.
	Extensions []string
	// Note takes what the scan writes to stderr.
	Note func(line string)
}

// evidence is a match the scan reads again after the batches: a parse error, a retry candidate or a Rails model.
type evidence struct {
	match *polyglot.Match
	// external is the model a Rails lookup names and does not declare.
	external string
}

type scanner struct {
	request  ScanRequest
	binary   string
	findings []Finding
	evidence map[string][]evidence
	// files is the order evidence was first seen in.
	files        []string
	scanned      map[string]bool
	skipped      []SkippedFile
	skippedIndex map[string]int
	skippedPaths map[string]bool
}

// Run scans the request's files and folders.
func Run(ctx context.Context, request ScanRequest) (Scan, error) {
	if request.Extensions == nil {
		request.Extensions = sharedExtensions
	}
	if len(request.Paths) == 0 {
		return Scan{}, lwconfig.NewUsageError("Pass at least one source file or directory to polyglot.")
	}
	inputs, err := resolveInputs(request.Env, request.Paths, request.Extensions)
	if err != nil {
		return Scan{}, err
	}
	baseArgs := []string{"scan", "--config", request.Config, "--custom-languages", "ignore", "--json=stream",
		"--inspect=entity", "--globs", excludedDirectories}
	for _, ruleID := range request.DisabledRules {
		baseArgs = append(baseArgs, "--off="+ruleID)
	}
	baseCost := argCost("--")
	for _, argument := range baseArgs {
		baseCost += argCost(argument)
	}
	budget := max(1024, argumentBudget()-baseCost)
	filtered, err := applyIgnoreFilter(request, inputs, budget)
	if err != nil {
		return Scan{}, err
	}
	if len(filtered.paths) == 0 {
		return Scan{}, nil
	}
	binary := polyglot.Binary(request.PackageRoot)
	if binary == "" {
		request.Note(unavailableReason)
		var scan Scan
		for _, input := range filtered.paths {
			relative := request.Env.Path.Relative(request.Env.Cwd, request.Env.Cwd, input)
			if relative == "" {
				relative = "."
			}
			scan.SkippedFiles = append(scan.SkippedFiles, SkippedFile{relative, unavailableReason})
		}
		return scan, nil
	}
	s := &scanner{request: request, binary: binary, evidence: map[string][]evidence{}, scanned: map[string]bool{},
		skippedIndex: map[string]int{}, skippedPaths: map[string]bool{}}
	var plain []string
	for _, input := range filtered.paths {
		batches, hasGlobs := filtered.directoryGlobs[input]
		if !hasGlobs {
			plain = append(plain, input)
			continue
		}
		if len(batches) == 0 {
			file := s.relativeToCwd(input)
			if file == "" {
				file = "."
			}
			s.skip(SkippedFile{file, tooManyExclusionsReason})
		}
	}
	// The folders with exclusions come first, each from inside itself, so that its globs are relative to it.
	for _, input := range filtered.paths {
		for _, globs := range filtered.directoryGlobs[input] {
			if err := s.runBatch(ctx, input, append(slices.Clone(baseArgs), globs...), []string{input}); err != nil {
				return Scan{}, err
			}
		}
	}
	for _, batch := range batchInputs(budget, plain) {
		if err := s.runBatchWithSplit(ctx, baseArgs, batch); err != nil {
			return Scan{}, err
		}
	}
	for _, input := range filtered.explicit {
		if !s.scanned[input] && !s.skippedPaths[input] {
			return Scan{}, lwconfig.NewUsageError("No polyglot scan result for explicit source file: " + input)
		}
	}
	if len(s.scanned) == 0 && len(s.skipped) == 0 {
		return Scan{}, lwconfig.NewUsageError("No supported source files were scanned.")
	}
	findings, rejected, err := s.finalize(ctx)
	if err != nil {
		return Scan{}, err
	}
	for _, skipped := range rejected {
		delete(s.scanned, request.Env.Resolve(skipped.File))
		s.skip(skipped)
	}
	// Batches finish in any order; the report is the same every time.
	slices.SortStableFunc(s.skipped, func(left, right SkippedFile) int { return strings.Compare(left.File, right.File) })
	return Scan{ScannedFiles: len(s.scanned), SkippedFiles: s.skipped, Findings: findings}, nil
}

// skip records a skipped file; a later reason for the same file replaces the earlier one in its place.
func (s *scanner) skip(file SkippedFile) {
	if index, seen := s.skippedIndex[file.File]; seen {
		s.skipped[index] = file
		return
	}
	s.skippedIndex[file.File] = len(s.skipped)
	s.skipped = append(s.skipped, file)
}

type inputs struct {
	// paths are the absolute files and folders, without repeats, in the order given.
	paths []string
	// explicit are those of them that are files.
	explicit []string
}

func resolveInputs(env *finish.Env, paths []string, extensions []string) (inputs, error) {
	var resolved inputs
	requestedBefore, added := map[string]bool{}, map[string]bool{}
	for _, requested := range paths {
		if requestedBefore[requested] {
			continue
		}
		requestedBefore[requested] = true
		input := env.Resolve(requested)
		info, err := observed.Stat(input)
		if isMissing(err) {
			return inputs{}, lwconfig.NewUsageError("Polyglot input does not exist: " + input)
		}
		if err != nil {
			return inputs{}, err
		}
		isFile := info.Mode().IsRegular()
		if !info.IsDir() && !(isFile && slices.Contains(extensions, jskit.ToLowerCase(jskit.NodeExtname(input)))) {
			return inputs{}, lwconfig.NewUsageError("Expected a directory or a " + disjunction(extensions) + " file: " + input)
		}
		if input, err = diskSpelling(input); err != nil {
			return inputs{}, err
		}
		if added[input] {
			continue
		}
		added[input] = true
		resolved.paths = append(resolved.paths, input)
		if isFile {
			resolved.explicit = append(resolved.explicit, input)
		}
	}
	return resolved, nil
}

func isMissing(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err != nil && isMissingPathError(err)
}

// disjunction is Intl.ListFormat('en-GB', { type: 'disjunction' }).
func disjunction(items []string) string {
	last := len(items) - 1
	if last == 0 {
		return items[0]
	}
	return strings.Join(items[:last], ", ") + " or " + items[last]
}

var statusLine = jsre.MustCompile(`^sg: entity\|file\|(.+): (language=\w+,appliedRuleCount=\d+|skipped=\w+)$`, "")
var summaryLine = jsre.MustCompile(`^sg: summary\|file: scannedFileCount=\d+,skippedFileCount=\d+`, "")

// batchReport is what one process said on stderr.
type batchReport struct {
	finished bool
	failure  string
}

func (s *scanner) readStatus(report *batchReport, line string) {
	if event := statusLine.Exec(line); event != nil {
		file, _ := event.Group(1)
		status, _ := event.Group(2)
		s.recordStatus(file, status)
	} else if summaryLine.Test(line) {
		report.finished = true
	} else if !strings.HasPrefix(line, "sg: ") && report.failure == "" {
		report.failure = jskit.Trim(line)
	}
}

func (s *scanner) recordStatus(file, status string) {
	if strings.HasPrefix(status, "language=") || status == "skipped=emptyFile" {
		s.scanned[s.request.Env.Resolve(file)] = true
		return
	}
	relative := s.relativeToCwd(file)
	s.skippedPaths[s.request.Env.Resolve(file)] = true
	if _, seen := s.skippedIndex[relative]; !seen {
		s.skip(SkippedFile{relative, status})
	}
}

// relativeToCwd is the file below the working directory, with forward slashes. The scanner reports paths as given, so
// a linked spelling of the working directory is compared through its real path.
func (s *scanner) relativeToCwd(file string) string {
	env := s.request.Env
	inside := func(path string) (string, bool) {
		relative := env.Path.Relative(env.Cwd, env.Cwd, path)
		escapes := relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
			filepath.IsAbs(relative)
		return relative, !escapes
	}
	relative, ok := inside(file)
	if !ok {
		// A file deleted after the scanner reported it keeps its original spelling.
		if real, err := observed.Realpath(env.Resolve(file)); err == nil {
			if realRelative, realInside := inside(real); realInside {
				relative = realRelative
			}
		}
	}
	return system.ToPosixPath(relative)
}

type rubyMatch struct {
	MetaVariables struct {
		Single struct {
			External struct {
				Text string `json:"text"`
			} `json:"EXTERNAL"`
		} `json:"single"`
	} `json:"metaVariables"`
}

func isSyntaxError(ruleID string) bool {
	return ruleID == "syntax-error" || strings.HasPrefix(ruleID, "polyglot-parse-error-")
}

func (s *scanner) record(parsed *polyglot.Match, line []byte) error {
	file := s.relativeToCwd(parsed.File)
	item := evidence{match: parsed}
	if parsed.RuleID == rubyLookupRule {
		var lookup rubyMatch
		if err := json.Unmarshal(line, &lookup); err != nil {
			return errors.New("ast-grep returned malformed match JSON.")
		}
		item.external = lookup.MetaVariables.Single.External.Text
	}
	if !isSyntaxError(parsed.RuleID) && !polyglot.IsRetryCandidate(parsed.RuleID) &&
		parsed.RuleID != rubyModelEvidenceRule && item.external == "" {
		s.findings = append(s.findings, newFinding(file, parsed.RuleID, parsed.Message, parsed.Range.Start.Line,
			parsed.Range.Start.Column))
		return nil
	}
	if _, seen := s.evidence[file]; !seen {
		s.files = append(s.files, file)
	}
	s.evidence[file] = append(s.evidence[file], item)
	return nil
}

func newFinding(file, ruleID, message string, row, column int) Finding {
	return Finding{File: file, Line: row + 1, Column: column + 1, RuleID: ruleID, Message: message,
		ContextualReason: requestBudgetReviewReasons[ruleID]}
}

func (s *scanner) runBatch(ctx context.Context, directory string, args, batch []string) error {
	var report batchReport
	err := polyglot.ScanCommand{
		Binary: s.binary,
		Dir:    directory,
		Args:   append(append(slices.Clone(args), "--"), batch...),
		Match:  s.record,
		Status: func(line string) { s.readStatus(&report, line) },
	}.Run(ctx)
	var start *polyglot.StartError
	var exited *polyglot.ExitError
	switch {
	case errors.As(err, &start):
		reason := start.Code
		if reason == "" {
			reason = start.Error()
		}
		return &spawnError{message: "spawn " + s.binary + " " + reason, code: start.Code}
	case errors.As(err, &exited) && report.failure == "":
		return lwconfig.NewError(exited.Error())
	case err != nil && !errors.As(err, &exited):
		return lwconfig.NewError(err.Error())
	case report.failure != "":
		return lwconfig.NewError(report.failure)
	case !report.finished:
		return lwconfig.NewError("ast-grep did not report a scan summary.")
	}
	return nil
}

type spawnError struct{ message, code string }

func (failure *spawnError) Error() string { return failure.message }

func (s *scanner) runBatchWithSplit(ctx context.Context, args, batch []string) error {
	// A batch runs in the command's own directory.
	err := s.runBatch(ctx, s.request.Env.Cwd, args, batch)
	var failure *spawnError
	if len(batch) <= 1 || !errors.As(err, &failure) || (failure.code != "E2BIG" && failure.code != "ENAMETOOLONG") {
		return err
	}
	middle := len(batch) / 2
	if err := s.runBatchWithSplit(ctx, args, batch[:middle]); err != nil {
		return err
	}
	return s.runBatchWithSplit(ctx, args, batch[middle:])
}

// finalize retries the files a parser rejected, resolves the Rails lookups and orders the findings; it also returns
// the files that keep a parse error and are only skipped for it.
func (s *scanner) finalize(ctx context.Context) ([]Finding, []SkippedFile, error) {
	retries, err := s.retry(ctx)
	if err != nil {
		return nil, nil, err
	}
	replaced := map[string]bool{}
	var recovered []Finding
	var skipped []SkippedFile
	for _, file := range s.files {
		index := slices.IndexFunc(s.evidence[file], func(item evidence) bool { return isSyntaxError(item.match.RuleID) })
		if index < 0 {
			continue
		}
		replaced[file] = true
		retry := retries[file]
		if retry.Error != "" {
			return nil, nil, lwconfig.NewError(retry.Error)
		}
		if retry.Matches == nil {
			match := s.evidence[file][index].match
			line, column := match.Range.Start.Line+1, match.Range.Start.Column+1
			if skipOnlyParseErrors[match.RuleID] {
				skipped = append(skipped, SkippedFile{file, fmt.Sprintf("Line %d, column %d: %s", line, column, match.Message)})
				continue
			}
			return nil, nil, lwconfig.NewUsageError(fmt.Sprintf("%s:%d:%d: %s", file, line, column, match.Message))
		}
		for _, match := range retry.Matches {
			recovered = append(recovered, newFinding(file, match.RuleID, match.Message, match.Range.Start.Line,
				match.Range.Start.Column))
		}
	}
	findings := s.findings
	if len(replaced) > 0 {
		findings = append(slices.DeleteFunc(findings, func(finding Finding) bool { return replaced[finding.File] }),
			recovered...)
	}
	findings = append(findings, s.rubyLookups(replaced)...)
	jskit.SortStable(findings, func(left, right Finding) int {
		if order := jskit.LocaleCompare(left.File, right.File); order != 0 {
			return order
		}
		if left.Line != right.Line {
			return left.Line - right.Line
		}
		if left.Column != right.Column {
			return left.Column - right.Column
		}
		return jskit.LocaleCompare(left.RuleID, right.RuleID)
	})
	// Explicit files can overlap with a directory passed on the same command line.
	return slices.CompactFunc(findings, func(left, right Finding) bool {
		return left.File == right.File && left.Line == right.Line && left.Column == right.Column && left.RuleID == right.RuleID
	}), skipped, nil
}

func (s *scanner) posixDirectory(file string) string {
	return system.ToPosixPath(s.request.Env.Path.Dirname(s.request.Env.Resolve(file)))
}

func railsAppDirectory(directory string) string {
	if index := strings.LastIndex(directory, "/app/"); index >= 0 {
		return directory[:index+len("/app")]
	}
	return directory
}

// addRubyModel makes the model visible to its siblings and, from app/models, to the rest of its Rails app.
func addRubyModel(models map[string]bool, directory, name string) {
	models[directory+"/"+name] = true
	app := railsAppDirectory(directory)
	modelsDirectory := app + "/models"
	// A nested folder alone cannot establish a namespace. Keep the full constant declared by the class.
	nestedModel := strings.HasPrefix(directory, modelsDirectory+"/") && strings.Contains(name, "::")
	if directory == modelsDirectory || nestedModel {
		models[app+"/"+name] = true
	}
}

// rubyLookups restricts cross-file constants to siblings or the same Rails app. It never reads beyond the scanner's
// inputs or lets a skipped model file provide evidence.
func (s *scanner) rubyLookups(replaced map[string]bool) []Finding {
	models := map[string]bool{}
	type candidate struct {
		file string
		item evidence
	}
	var candidates []candidate
	for _, file := range s.files {
		if replaced[file] {
			continue
		}
		directory := s.posixDirectory(file)
		for _, item := range s.evidence[file] {
			if item.match.RuleID == rubyModelEvidenceRule {
				addRubyModel(models, directory, item.match.Text)
			}
			if item.external != "" {
				candidates = append(candidates, candidate{file, item})
			}
		}
	}
	var findings []Finding
	for _, found := range candidates {
		directory := s.posixDirectory(found.file)
		app := railsAppDirectory(directory)
		if models[directory+"/"+found.item.external] || models[app+"/"+found.item.external] {
			match := found.item.match
			findings = append(findings, newFinding(found.file, match.RuleID, match.Message, match.Range.Start.Line,
				match.Range.Start.Column))
		}
	}
	return findings
}
