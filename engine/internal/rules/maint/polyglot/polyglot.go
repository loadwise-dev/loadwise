// Package polyglot holds the maintainability checks of non-JavaScript sources, which run the ast-grep binary with the
// rules in rules.json.
//
// Analyze returns an error when the analysis cannot run.
package polyglot

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

//go:embed rules.json
var rulesJSON []byte

type language struct {
	Name       string   `json:"name"`
	Parser     string   `json:"parser"`
	Extensions []string `json:"extensions"`
	Rules      string   `json:"rules"`
}

type languageGroup struct {
	language *language
	files    []string
}

var loadLanguages = sync.OnceValues(func() ([]language, error) {
	var data struct {
		Languages []language `json:"languages"`
	}
	if err := json.Unmarshal(rulesJSON, &data); err != nil {
		return nil, err
	}
	return data.Languages, nil
})

const (
	maxCommandUnits           = 28000
	maxFilesPerBatch          = 400
	maxDebuggerMatchesPerFile = 128
	parameterListID           = "parameter-list-candidate"
	parameterSlotID           = "parameter-slot-candidate"
	// batchWorkers is how many ast-grep processes run at once; each one is multi-threaded already.
	batchWorkers = 3
)

// compatibilityCandidates are the candidate rule ids of polyglot-compatibility.ts.
var compatibilityCandidates = map[string]bool{
	"csharp-conditional-access-in-error": true, "go-new-call-candidate": true,
	"kotlin-annotated-function-type-candidate": true, "c-typeof-address-candidate": true,
}

// Request is what analyzePolyglot reads: project-relative files with forward slashes.
type Request struct {
	Root  string
	Files []string
	// HeaderLanguages names the language of each `.h` file among Files that is not C.
	HeaderLanguages map[string]string
	// PackageRoot is the Loadwise package, which holds polyglot/maintainability/sgconfig.yml and node_modules.
	PackageRoot string
	// ParameterLimit is the long-parameter-list limit for a file.
	ParameterLimit func(file string) float64
	// SkipHidden leaves an oversized generated file unparsed: a default report hides all that the scan finds in one.
	SkipHidden bool
}

// Result is the PolyglotAnalysis as JSON and the notes the scan writes to stderr.
type Result struct {
	Analysis json.RawMessage
	Notes    []string
	// Unsupported is always empty: the scan covers everything analyzePolyglot does.
	Unsupported string
}

const emptyAnalysis = `{"findings":[],"languageCounts":{},"unparsable":[]}`

type position struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

type match struct {
	RuleID   string `json:"ruleId"`
	Message  string `json:"message"`
	File     string `json:"file"`
	Text     string `json:"text"`
	Language string `json:"language"`
	Range    struct {
		Start      *position `json:"start"`
		End        *position `json:"end"`
		ByteOffset struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"byteOffset"`
	} `json:"range"`
}

type related struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

type finding struct {
	File    string    `json:"file"`
	Line    int       `json:"line"`
	Column  int       `json:"column"`
	RuleID  string    `json:"ruleId"`
	Message string    `json:"message"`
	Related []related `json:"related,omitempty"`
	// ContextualReason keeps the finding out of the default report.
	ContextualReason string `json:"contextualReason,omitempty"`
}

type unparsableFile struct {
	File       string `json:"file"`
	ParseError string `json:"parseError"`
}

const missingAstGrepNote = "Note: the ast-grep binary is not installed; skipping non-JavaScript maintainability checks."

type scan struct {
	// ctx stops parser batches and retries when the check ends.
	ctx        context.Context
	request    Request
	binary     string
	config     string
	findings   []finding
	unparsable []unparsableFile
	duplicates *duplicateIndex
	notes      []string
	// goPackages holds the sources of the Go folders whose long parameter lists were looked into.
	goPackages map[string][]goSource
	// largeGoDeadline is the shared time budget of oversized Go retries, set by the first one.
	largeGoOnce     sync.Once
	largeGoDeadline time.Time
	// largeGoEarly holds oversized-Go retries started before the batches report, keyed by file.
	largeGoEarly map[string]*earlyRetry
	// headers holds the generatedHeader of each file asked about, by absolute path.
	headers sync.Map
	// packageFiles holds the composer.json and licence texts read for markForeignPackage, by absolute path: every file
	// of a folder asks about the same ones.
	packageFiles sync.Map
}

// earlyRetry is one retryLargeGo started speculatively; a file ast-grep does not skip as too large ignores it.
type earlyRetry struct {
	done     chan struct{}
	matches  []*match
	panicked any
}

// languages is how this request picks the language of each file: by name, else by extension.
func (request Request) languages() (func(file string) *language, error) {
	languages, err := loadLanguages()
	if err != nil {
		return nil, err
	}
	byName, byExtension := map[string]*language{}, map[string]*language{}
	for index := range languages {
		byName[languages[index].Name] = &languages[index]
		for _, extension := range languages[index].Extensions {
			byExtension[extension] = &languages[index]
		}
	}
	return func(file string) *language {
		if name := request.HeaderLanguages[file]; name != "" {
			return byName[name]
		}
		return byExtension[jskit.ToLowerCase(jskit.NodeExtname(file))]
	}, nil
}

func ruleConfig(packageRoot, name string) string {
	return filepath.Join(packageRoot, "polyglot", "maintainability", name)
}

// configFor is the ast-grep configuration that parses a language's files. ast-grep picks a file's parser by its
// name, so the C++ configuration reads `.h` as C++ and is used for C++ files only.
func (s *scan) configFor(languageName string) string {
	if languageName == "C++" {
		return ruleConfig(s.request.PackageRoot, "sgconfig-cpp-headers.yml")
	}
	return s.config
}

// Analyze is analyzePolyglot for a full scan (duplicates included).
func Analyze(request Request) (Result, error) {
	return AnalyzeContext(context.Background(), request)
}

// AnalyzeContext also stops parser batches and retries when the check ends.
func AnalyzeContext(parent context.Context, request Request) (Result, error) {
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	languageOf, err := request.languages()
	if err != nil {
		return Result{}, err
	}
	var groups []*languageGroup
	groupOf := map[string]*languageGroup{}
	firstPosition := make(map[string]int, len(request.Files))
	for index, file := range request.Files {
		if _, seen := firstPosition[file]; seen {
			continue
		}
		firstPosition[file] = index
		language := languageOf(file)
		if language == nil {
			return Result{}, errors.New("Unsupported non-JavaScript extension: " + file)
		}
		if groupOf[language.Name] == nil {
			groupOf[language.Name] = &languageGroup{language: language}
			groups = append(groups, groupOf[language.Name])
		}
		groupOf[language.Name].files = append(groupOf[language.Name].files, file)
	}
	if len(groups) == 0 {
		return Result{Analysis: json.RawMessage(emptyAnalysis)}, nil
	}
	binary := resolveAstGrepBinary(request.PackageRoot)
	if binary == "" {
		return Result{Analysis: json.RawMessage(emptyAnalysis), Notes: []string{missingAstGrepNote}}, nil
	}
	ctx, cancel := context.WithCancel(parent)
	s := &scan{
		ctx:        ctx,
		request:    request,
		binary:     binary,
		config:     ruleConfig(request.PackageRoot, "sgconfig.yml"),
		duplicates: newDuplicateIndex(),
	}
	defer func() {
		cancel()
		// Speculative retries may still own a child even when no batch needed their results.
		for _, early := range s.largeGoEarly {
			<-early.done
		}
	}()
	if request.ParameterLimit == nil {
		s.request.ParameterLimit = func(string) float64 { return 5 }
	}

	type batchJob struct {
		language *language
		args     []string
		files    []string
		output   *batchOutput
		err      error
		panicked any
		done     chan struct{}
	}
	var jobs []*batchJob
	for _, group := range groups {
		args := []string{"scan", "--config", s.configFor(group.language.Name), "--inline-rules", group.language.Rules, "--custom-languages",
			"ignore", "--json=stream", "--inspect=entity", "--"}
		used := 0
		for _, argument := range append([]string{binary}, args...) {
			used += jskit.Length(argument)*2 + 3
		}
		budget := maxCommandUnits - used
		var batch []string
		current := 0
		flush := func() {
			jobs = append(jobs, &batchJob{language: group.language, args: args, files: batch, done: make(chan struct{})})
			batch, current = nil, 0
		}
		for _, file := range group.files {
			units := jskit.Length(file)*2 + 3
			if units > budget {
				return Result{}, errors.New("Input path exceeds the parser command size limit: " + file)
			}
			if current+units > budget || len(batch) == maxFilesPerBatch {
				flush()
			}
			batch = append(batch, file)
			current += units
		}
		flush()
	}

	for _, group := range groups {
		if group.language.Name == "Go" {
			s.startEarlyLargeGo(group.language.Rules, group.files)
		}
	}

	slots := make(chan struct{}, max(batchWorkers, min(runtime.GOMAXPROCS(0)/2, 6)))
	for _, job := range jobs {
		go func() {
			slots <- struct{}{}
			defer func() { <-slots; close(job.done) }()
			defer func() { job.panicked = recover() }()
			if ctx.Err() != nil {
				return
			}
			job.output, job.err = s.runBatch(job.language, job.args, job.files)
			if job.err == nil && ctx.Err() == nil {
				s.prepareBatchRetries(job.language, job.output)
				s.readHeaders(job.language, job.output)
			}
		}()
	}
	var failure error
	var batchPanic any
	for _, job := range jobs {
		<-job.done
		if batchPanic == nil && job.panicked != nil {
			batchPanic = job.panicked
			cancel()
		}
		if batchPanic != nil {
			continue
		}
		if failure == nil {
			failure = ctx.Err()
		}
		if failure != nil {
			continue
		}
		if job.err != nil {
			s.skipParserFailure(job.language.Parser, job.files, job.err)
			continue
		}
		failure = s.recordBatch(job.language, job.output)
		if failure != nil {
			cancel()
		}
	}
	if batchPanic != nil {
		panic(batchPanic)
	}
	if failure != nil {
		return Result{}, failure
	}

	s.findings = append(s.findings, s.duplicates.results()...)
	jskit.SortStable(s.findings, func(left, right finding) int {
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
	s.sortUnparsable(firstPosition)
	return Result{Analysis: s.marshal(groups), Notes: s.notes}, nil
}

// sortUnparsable lists the skipped files in input order; ast-grep reports files in the order its threads finish.
func (s *scan) sortUnparsable(firstPosition map[string]int) {
	jskit.SortStable(s.unparsable, func(left, right unparsableFile) int {
		return firstPosition[left.File] - firstPosition[right.File]
	})
}

func (s *scan) marshal(groups []*languageGroup) json.RawMessage {
	var buffer bytes.Buffer
	encode := func(value any) {
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(value)
		buffer.Truncate(buffer.Len() - 1)
	}
	findings := s.findings
	if findings == nil {
		findings = []finding{}
	}
	unparsable := s.unparsable
	if unparsable == nil {
		unparsable = []unparsableFile{}
	}
	buffer.WriteString(`{"findings":`)
	encode(findings)
	buffer.WriteString(`,"languageCounts":{`)
	for index, group := range groups {
		if index > 0 {
			buffer.WriteByte(',')
		}
		encode(group.language.Name)
		buffer.WriteString(":" + strconv.Itoa(len(group.files)))
	}
	buffer.WriteString(`},"unparsable":`)
	encode(unparsable)
	buffer.WriteByte('}')
	return json.RawMessage(buffer.Bytes())
}

// batchOutput is what one ast-grep process reported, before the matches are recorded.
type batchOutput struct {
	files           []string
	matchesByFile   map[string][]*match
	fileOrder       []string
	debuggerMatches map[string]int
	unverified      map[string]string
	unverifiedOrder []string
	largeGoByFile   map[string][]*match
	retriedByFile   map[string]retryResult
	retriesPrepared bool
}

type retryResult struct {
	matches []*match
	err     error
}

var statusLine = regexp.MustCompile(`^sg: entity\|file\|(.+): (?:language=(\w+),appliedRuleCount=(\d+)|skipped=(\w+))$`)

func (s *scan) relative(file string) string {
	absolute := file
	if !filepath.IsAbs(file) {
		absolute = filepath.Join(s.request.Root, file)
	}
	relative, err := filepath.Rel(filepath.Clean(s.request.Root), absolute)
	if err != nil {
		return filepath.ToSlash(file)
	}
	return filepath.ToSlash(relative)
}

// batchStatus is what the parser's status lines on stderr say about one batch.
type batchStatus struct {
	parser      string
	lowerParser string
	expected    map[string]bool
	output      *batchOutput
	scanned     map[string]bool
	summary     bool
	failure     string
}

func (status *batchStatus) readLine(s *scan, line string) {
	if event := statusLine.FindStringSubmatch(line); event != nil {
		file := s.relative(event[1])
		count, _ := strconv.Atoi(event[3])
		switch {
		case status.expected[file] && ((strings.ToLower(event[2]) == status.lowerParser && count > 0) || event[4] == "emptyFile"):
			status.scanned[file] = true
		case status.expected[file]:
			if _, found := status.output.unverified[file]; !found {
				status.output.unverifiedOrder = append(status.output.unverifiedOrder, file)
			}
			status.output.unverified[file] = event[4]
		case status.failure == "":
			status.failure = "Could not verify " + file + " with the " + status.parser + " parser."
		}
	} else if strings.HasPrefix(line, "sg: summary|file: scannedFileCount=") {
		status.summary = true
	} else if jskit.Trim(line) != "" && !strings.HasPrefix(line, "sg: ") && status.failure == "" {
		status.failure = jskit.Trim(line)
	}
}

// runBatch is the process half of scanBatch: it starts ast-grep over the files and checks that it verified each one.
func (s *scan) runBatch(language *language, args []string, files []string) (*batchOutput, error) {
	expected := map[string]bool{}
	for _, file := range files {
		expected[file] = true
	}
	output := &batchOutput{files: files, matchesByFile: map[string][]*match{}, debuggerMatches: map[string]int{},
		unverified: map[string]string{}}
	command := exec.CommandContext(s.ctx, s.binary, append(append([]string{}, args...), files...)...)
	command.Dir = s.request.Root
	s.observeFiles(files)
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := s.start(command); err != nil {
		return nil, newStartError(s.binary, err)
	}
	var matchErr error
	var matchPanic any
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		defer func() {
			if matchPanic = recover(); matchPanic != nil {
				// The parser may still be writing while the caller reads stderr.
				_, _ = io.Copy(io.Discard, stdout)
			}
		}()
		matchErr = readMatches(stdout, func(parsed *match) error { return output.addMatch(s, expected, parsed) })
	}()
	status := batchStatus{parser: language.Parser, lowerParser: strings.ToLower(language.Parser), expected: expected,
		output: output, scanned: map[string]bool{}}
	reader := bufio.NewReaderSize(stderr, 1<<16)
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			status.readLine(s, line)
		}
		if readErr != nil {
			if readErr != io.EOF {
				status.failure = readErr.Error()
			}
			break
		}
	}
	wait.Wait()
	waitErr := finish(command)
	if matchPanic != nil {
		panic(matchPanic)
	}
	switch {
	case matchErr != nil:
		return nil, matchErr
	case status.failure != "":
		return nil, errors.New(status.failure)
	case waitErr != nil:
		return nil, waitErr
	case !status.summary:
		return nil, errors.New("Parser omitted its scan summary.")
	}
	for _, file := range files {
		if _, found := output.unverified[file]; !status.scanned[file] && !found {
			return nil, errors.New("No parser result for " + file)
		}
	}
	return output, nil
}

func (output *batchOutput) addMatch(s *scan, expected map[string]bool, parsed *match) error {
	file := parsed.File
	if !expected[file] {
		file = s.relative(parsed.File)
	}
	if !expected[file] {
		return errors.New("Unexpected parser result for " + file)
	}
	if strings.HasPrefix(parsed.RuleID, "python-debugger-") {
		output.debuggerMatches[file]++
		if output.debuggerMatches[file] > maxDebuggerMatchesPerFile {
			return nil
		}
		compactDebuggerMatch(parsed)
	}
	if _, found := output.matchesByFile[file]; !found {
		output.fileOrder = append(output.fileOrder, file)
	}
	output.matchesByFile[file] = append(output.matchesByFile[file], parsed)
	return nil
}

var leadingWord = regexp.MustCompile(`^\w+`)

// compactDebuggerMatch keeps only the identifier that the call uses or the import supplies.
func compactDebuggerMatch(parsed *match) {
	evidence := ""
	switch parsed.RuleID {
	case "python-debugger-binding":
		evidence = parsed.Text
	case "python-debugger-import":
		evidence = "pdb"
		if strings.HasPrefix(parsed.Text, "from") {
			evidence = "set_trace"
		}
	case "python-debugger-call":
		evidence = leadingWord.FindString(parsed.Text)
	}
	parsed.Text = evidence
}

// prepareBatchRetries runs retryLargeGo and retryCompatibility concurrently for one batch's output.
func (s *scan) prepareBatchRetries(language *language, output *batchOutput) {
	if output.retriesPrepared {
		return
	}
	output.retriesPrepared = true
	var largeGoFiles []string
	for _, file := range output.unverifiedOrder {
		if output.unverified[file] == "fileTooLarge" && language.Name == "Go" {
			largeGoFiles = append(largeGoFiles, file)
		}
	}
	var retryJobs []compatRetryJob
	for _, file := range output.fileOrder {
		if _, found := output.unverified[file]; found {
			continue
		}
		matches := output.matchesByFile[file]
		if !containsMatch(matches, isSyntaxError) {
			continue
		}
		var evidence []*match
		for _, candidate := range matches {
			if isCompatibilityMatch(candidate) {
				evidence = append(evidence, candidate)
			}
		}
		retryJobs = append(retryJobs, compatRetryJob{file: file, filename: filepath.Join(s.request.Root, file), evidence: evidence})
	}

	if len(largeGoFiles) > 0 {
		s.largeGoOnce.Do(func() { s.largeGoDeadline = time.Now().Add(largeGoRetryBudget) })
		var retryPanic any
		var retries sync.WaitGroup
		retries.Go(func() {
			defer func() { retryPanic = recover() }()
			results := make([][]*match, len(largeGoFiles))
			parallel.For(len(largeGoFiles), 6, func(index int) {
				results[index] = s.largeGoRetry(language.Rules, largeGoFiles[index])
			})
			output.largeGoByFile = make(map[string][]*match, len(largeGoFiles))
			for index, file := range largeGoFiles {
				output.largeGoByFile[file] = results[index]
			}
		})
		defer func() {
			retries.Wait()
			if retryPanic != nil {
				panic(retryPanic)
			}
		}()
	}

	if len(retryJobs) == 1 {
		job := retryJobs[0]
		retried, err := s.retryCompatibility(language.Rules, job.filename, job.evidence)
		output.retriedByFile = map[string]retryResult{job.file: {matches: retried, err: err}}
	} else if len(retryJobs) > 1 {
		output.retriedByFile = s.retryCompatibilityBatch(language.Rules, retryJobs)
	}
}

// recordBatch is the recording half of scanBatch, in the JavaScript's order: unverified files, then each file's matches.
func (s *scan) recordBatch(language *language, output *batchOutput) error {
	s.prepareBatchRetries(language, output)
	for _, file := range output.unverifiedOrder {
		skipped := output.unverified[file]
		if skipped == "fileTooLarge" && language.Name == "Go" && output.largeGoByFile[file] != nil {
			if err := s.recordFileMatches(language, file, output.largeGoByFile[file], true); err != nil {
				return err
			}
			continue
		}
		reason := "Could not verify this file with the " + language.Parser + " parser."
		if skipped == "fileTooLarge" {
			reason = "The file exceeds the " + language.Parser + " parser size limit."
		}
		s.unparsable = append(s.unparsable, unparsableFile{File: file, ParseError: file + ": " + reason})
	}
	incomplete := 0
	for _, file := range output.fileOrder {
		if _, found := output.unverified[file]; found {
			continue
		}
		complete := output.debuggerMatches[file] <= maxDebuggerMatchesPerFile
		if !complete {
			incomplete++
		}
		if res, ok := output.retriedByFile[file]; ok {
			if res.err != nil {
				s.skipParserFailure(language.Parser, []string{file}, res.err)
				continue
			}
			if err := s.recordFileMatchesWithRetry(language, file, output.matchesByFile[file], complete, &res); err != nil {
				return err
			}
			continue
		}
		if err := s.recordFileMatches(language, file, output.matchesByFile[file], complete); err != nil {
			return err
		}
	}
	if incomplete > 0 {
		s.notes = append(s.notes, "Note: Python debugger evidence exceeded the per-file limit for "+
			strconv.Itoa(incomplete)+" file(s).")
	}
	return nil
}

func isSyntaxError(parsed *match) bool {
	return parsed.RuleID == "syntax-error" || strings.HasPrefix(parsed.RuleID, "polyglot-parse-error-")
}

func isCompatibilityMatch(parsed *match) bool {
	return isSyntaxError(parsed) || compatibilityCandidates[parsed.RuleID]
}

func (s *scan) recordFileMatches(language *language, file string, matches []*match, debuggerEvidenceComplete bool) error {
	return s.recordFileMatchesWithRetry(language, file, matches, debuggerEvidenceComplete, nil)
}

// retryFromMatches retries a file with a syntax error, using the compatibility matches found in it.
func (s *scan) retryFromMatches(language *language, file string, matches []*match) ([]*match, error) {
	var evidence []*match
	for _, candidate := range matches {
		if isCompatibilityMatch(candidate) {
			evidence = append(evidence, candidate)
		}
	}
	return s.retryCompatibility(language.Rules, filepath.Join(s.request.Root, file), evidence)
}

func (s *scan) recordFileMatchesWithRetry(language *language, file string, matches []*match, debuggerEvidenceComplete bool, preRetried *retryResult) error {
	var bodies []*match
	for _, parsed := range matches {
		if !isSyntaxError(parsed) {
			continue
		}
		var retried []*match
		if preRetried != nil {
			retried = preRetried.matches
		} else {
			var err error
			retried, err = s.retryFromMatches(language, file, matches)
			if err != nil {
				return err
			}
		}
		if retried == nil {
			s.unparsable = append(s.unparsable, unparsableFile{File: file, ParseError: file + ":" +
				strconv.Itoa(parsed.Range.Start.Line+1) + ":" + strconv.Itoa(parsed.Range.Start.Column+1) + " " + parsed.Message})
			return nil
		}
		matches = retried
		break
	}
	recordedBefore := len(s.findings)
	for _, parsed := range matches {
		if isCompatibilityMatch(parsed) || strings.HasPrefix(parsed.RuleID, "python-debugger-") ||
			parsed.RuleID == parameterListID || parsed.RuleID == parameterSlotID {
			continue
		}
		if parsed.RuleID == "duplicate-body-candidate" {
			if parsed.Range.End != nil {
				bodies = append(bodies, parsed)
			}
			continue
		}
		s.findings = append(s.findings, finding{File: file, Line: parsed.Range.Start.Line + 1,
			Column: parsed.Range.Start.Column + 1, RuleID: parsed.RuleID, Message: parsed.Message})
	}
	if err := s.markGenerated(language, file, s.findings[recordedBefore:]); err != nil {
		return err
	}
	s.markForeignPackage(file, s.findings[recordedBefore:])
	if language.Name == "Python" && debuggerEvidenceComplete {
		s.addPythonDebuggerFindings(file, matches)
	}
	if err := s.recordDuplicateBodies(language, file, bodies); err != nil {
		return err
	}
	return s.recordParameterLists(file, matches)
}

// markGenerated treats the nesting of generated code as the JavaScript scan does.
func (s *scan) markGenerated(language *language, file string, findings []finding) error {
	if len(findings) == 0 {
		return nil
	}
	generated, err := s.isGenerated(language, file)
	if err != nil || !generated {
		return err
	}
	for index := range findings {
		findings[index].ContextualReason = architecturequalitydata.GeneratedSourceReason
	}
	return nil
}

// foreignPackageReason matches the JavaScript scan's reason for files of a separately licensed composer package.
const foreignPackageReason = "This file belongs to a separately licensed package whose composer.json names another vendor and other authors than the project's. Check upstream before editing the copy."

// markForeignPackage gives the findings of a file inside another vendor's composer package the reason the JavaScript
// scan gives, so a vendored PHP library is treated like a vendored JavaScript one.
func (s *scan) markForeignPackage(file string, findings []finding) {
	isOpen := func(candidate finding) bool { return candidate.ContextualReason == "" }
	if !slices.ContainsFunc(findings, isOpen) {
		return
	}
	read := func(name string) string {
		if text, known := s.packageFiles.Load(name); known {
			return text.(string)
		}
		text := sharedmisc.ReadDistributionMetadata(observed.FS(), name)
		s.packageFiles.Store(name, text)
		return text
	}
	if maintanalysis.ForeignPackageRoot(read, filepath.ToSlash(s.request.Root), file) == "" {
		return
	}
	for index := range findings {
		if isOpen(findings[index]) {
			findings[index].ContextualReason = foreignPackageReason
		}
	}
}

func (s *scan) isGenerated(language *language, file string) (bool, error) {
	return s.hasGeneratedHeader(filepath.Join(s.request.Root, filepath.FromSlash(file)), language.Name == "Rust")
}

// recordDuplicateBodies leaves generated files out: their repeated bodies are the generator's to change.
func (s *scan) recordDuplicateBodies(language *language, file string, bodies []*match) error {
	if len(bodies) == 0 {
		return nil
	}
	generated, err := s.isGenerated(language, file)
	if err != nil || generated {
		return err
	}
	for _, body := range bodies {
		s.duplicates.add(language.Name, file, body)
	}
	return nil
}
