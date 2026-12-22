package engine

import (
	"bytes"
	"fmt"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The standalone sweep is checkStandaloneFile of lib/reliability/standalone-sources.ts: the reliability entries that
// read syntax only, on source files no program of the scan holds. Node lists the files and records what the engine
// answers for each.

const standalonePillar = "reliability"

// maxStandaloneSourceBytes is maxComponentSourceBytes of lib/shared/system/component-source.ts.
const maxStandaloneSourceBytes = 1 << 20

// readStandaloneSource is readBoundedSourceBytes(...).toString('utf8') for the plain case: a regular file within the
// size limit that holds valid UTF-8. For anything else (a missing or special file, one over the limit, which Node may
// still shorten, bytes Node replaces while decoding) it reports false and Node checks the file itself, which reports
// the failure in its own words.
func readStandaloneSource(path string) (string, bool) {
	info, err := observed.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxStandaloneSourceBytes {
		return "", false
	}
	bytes, err := observed.ReadFile(path)
	if err != nil || int64(len(bytes)) != info.Size() || !utf8.Valid(bytes) {
		return "", false
	}
	return string(bytes), true
}

// parseStandaloneSource is ts.createSourceFile(fileName, text, ScriptTarget.Latest, true).
func parseStandaloneSource(fileName string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/", false)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(fileName))
}

// standaloneEntryApplies reports whether some standalone entry would check the file: an entry's guard is the test its
// TypeScript function starts with (swallowedErrorApplies). An entry the scan skips still counts, so the skipped file
// is reported as it is when every rule runs.
func standaloneEntryApplies(analyzer *rule.Analyzer, context *rule.Context) bool {
	for hook := range analyzer.Order {
		for _, entry := range rule.Entries(hook) {
			if entry.Standalone && context.Applies(entry) {
				return true
			}
		}
	}
	return false
}

// standaloneUnparsed describes the syntax failures of a standalone file, each reason placed by the file's name below
// the working directory.
func standaloneUnparsed(scan *rule.Scan, file *ast.SourceFile, failures []*ast.Diagnostic) *protocol.Unparsed {
	name := scan.RelativeToWorkingDirectory(file.FileName())
	unparsed := &protocol.Unparsed{
		Failures: make([]protocol.SyntaxFailure, len(failures)),
		Reasons:  make([]string, len(failures)),
	}
	for index, failure := range failures {
		line, character := tsx.ECMALineAndCharacter(file, failure.Pos())
		unparsed.Failures[index] = protocol.SyntaxFailure{Code: int(failure.Code()), Line: line}
		unparsed.Reasons[index] = name + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + ") " + syntaxFailureMessage(file, failure)
	}
	return unparsed
}

// checkStandaloneSource is checkStandaloneFile once the text is read.
func checkStandaloneSource(scan *rule.Scan, fileName string, text string) protocol.StandaloneFile {
	result := protocol.StandaloneFile{File: fileName}
	analyzer := rule.AnalyzerFor(standalonePillar)
	if analyzer == nil {
		return result
	}
	file := parseStandaloneSource(fileName, text)
	context := rule.NewContext(scan, nil, file, standalonePillar)
	if failures := remainingSyntaxFailures(scan.FS, file, file.Diagnostics()); len(failures) > 0 {
		if standaloneEntryApplies(analyzer, context) {
			result.Unparsed = standaloneUnparsed(scan, file, failures)
		}
		return result
	}
	analyzer.AnalyzeFile(context)
	result.Findings = scan.Allowed(context.Findings())
	for index, finding := range result.Findings {
		if finding.Plans != nil {
			result.Plans = append(result.Plans, protocol.Plan{Finding: index, Plans: finding.Plans})
		}
	}
	return result
}

// checkStandaloneFile checks one file of the sweep. A file the engine cannot read as Node would is deferred to Node.
func (r *scanRun) checkStandaloneFile(fileName string) (result protocol.StandaloneFile) {
	fileName = tspath.NormalizeSlashes(fileName)
	defer func() {
		if failure := recover(); failure != nil {
			result = protocol.StandaloneFile{File: fileName, Error: fmt.Sprint(failure)}
			if _, isSkeleton := failure.(rule.NotPortedError); !isSkeleton {
				result.Stderr = []string{fmt.Sprintf("loadwise-engine: panic in the standalone check of %s: %v\n%s", fileName, failure, debug.Stack())}
			}
		}
	}()
	// The bounded reader goes directly to the OS, including when Node must handle the file.
	r.watch.file(fileName)
	if r.request.ReadStandaloneSources {
		return r.readAndCheckStandalone(fileName)
	}
	text, ok := readStandaloneSource(fileName)
	if !ok {
		return protocol.StandaloneFile{File: fileName, Deferred: true}
	}
	return checkStandaloneSource(r.scan, fileName, text)
}

// readAndCheckStandalone is checkStandaloneFile with its own read, for a caller that records a failed read itself.
func (r *scanRun) readAndCheckStandalone(fileName string) protocol.StandaloneFile {
	contents, err := system.ReadBoundedSourceBytes(r.scan.FS, fileName, "Standalone", compactInlineImages)
	if err != nil {
		reason := "Could not read standalone source"
		if code := system.ErrorCode(err); code != "" {
			reason += " (" + code + ")"
		}
		if rangeError, isRangeError := err.(*system.RangeError); isRangeError {
			reason = rangeError.Message
		}
		return protocol.StandaloneFile{File: fileName, Skipped: reason}
	}
	return checkStandaloneSource(r.scan, fileName, system.DecodeUTF8(contents))
}

// compactInlineImages adapts relmisc.CompactInlineImages, which reads the opened file, to the whole contents.
func compactInlineImages(contents []byte, size int, limit int) []byte {
	compact, ok := relmisc.CompactInlineImages(bytes.NewReader(contents), size, limit)
	if !ok {
		return nil
	}
	return compact
}

// standaloneReply answers the request's standalone files, in the order Node listed them. The files are checked side by
// side: each has its own context, and scan state is safe for concurrent use and independent of who asked first.
func (r *scanRun) standaloneReply() *protocol.Reply {
	files := make([]protocol.StandaloneFile, len(r.request.Standalone))
	var next atomic.Int64
	var wait sync.WaitGroup
	for range min(r.concurrency(), len(files)) {
		wait.Go(func() {
			for index := int(next.Add(1)) - 1; index < len(files); index = int(next.Add(1)) - 1 {
				files[index] = r.checkStandaloneFile(r.request.Standalone[index])
			}
		})
	}
	wait.Wait()
	return &protocol.Reply{Kind: "standalone", Standalone: files}
}
