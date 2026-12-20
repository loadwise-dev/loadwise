package formats

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	iofs "io/fs"
	"math"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// SARIF publishes a finding's fix only when every change re-verifies against the source on disk and no other
// proposal touches the same lines. Reading is bounded per report.
const (
	byteOrderMark         = "\uFEFF"
	maxSourceBytes        = 1 << 20
	maxReportSourceBytes  = 8 * maxSourceBytes
	maxReportPathLookups  = 256
	lineBreakCharacters   = "\r\n\u2028\u2029"
	sourceSeparatorChange = "\u2028\u2029"
)

type canonicalAnswer struct {
	path string
	ok   bool
}

type fixVerification struct {
	bytes      int64
	lookups    int
	incomplete bool
	paths      map[string]canonicalAnswer
	snapshots  map[string]*sourceSnapshot
}

func newFixVerification() *fixVerification {
	return &fixVerification{
		bytes:     maxReportSourceBytes,
		lookups:   maxReportPathLookups,
		paths:     map[string]canonicalAnswer{},
		snapshots: map[string]*sourceSnapshot{},
	}
}

type fixTarget struct {
	path    string
	uriPath string
}

type sourceSnapshot struct {
	sha256 string
	lines  []string
}

type fixSource struct {
	fixTarget
	*sourceSnapshot
}

type verifiedChange struct {
	source      *fixSource
	startLine   float64
	startColumn float64
	endColumn   float64
	inserted    string
}

type verifiedFix struct {
	description jsv.Value
	changes     []verifiedChange
}

type touchedLines struct {
	file        string
	first, last float64
}

type fixProposal struct {
	fix     *verifiedFix
	touched []touchedLines
}

func (r *renderer) isInDirectory(relative string) bool {
	if relative == "" || r.path.isAbsolute(relative) {
		return false
	}
	for _, part := range strings.FieldsFunc(relative, func(character rune) bool { return character == '/' || character == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

// readSource reads a regular, unlinked source file within the report's byte budget.
func (r *renderer) readSource(file string, verification *fixVerification) []byte {
	bytes, ok, err := r.fs.ReadSource(file, maxSourceBytes)
	if err != nil {
		throw(err)
	}
	if !ok {
		return nil
	}
	// One extra byte is reserved, as the JavaScript reads one past the size to notice a file that grew.
	capacity := int64(len(bytes)) + 1
	if capacity > verification.bytes {
		verification.incomplete = true
		return nil
	}
	verification.bytes -= capacity
	return bytes
}

func (r *renderer) canonicalPath(filename string, verification *fixVerification) (string, bool) {
	if known, ok := verification.paths[filename]; ok {
		return known.path, known.ok
	}
	if verification.lookups == 0 {
		verification.incomplete = true
		return "", false
	}
	verification.lookups--
	canonical, err := r.fs.Realpath(filename)
	answer := canonicalAnswer{path: canonical, ok: err == nil}
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		verification.incomplete = true
	}
	verification.paths[filename] = answer
	return answer.path, answer.ok
}

func (r *renderer) targetResolver(root, projectDirectory string, repository *repositoryPath, verification *fixVerification) func(string) (fixTarget, bool) {
	project := r.path.resolve(projectDirectory)
	return func(file string) (fixTarget, bool) {
		if verification.incomplete || strings.Contains(file, "\x00") {
			return fixTarget{}, false
		}
		absolute := r.path.resolve(root, file)
		canonicalProject, ok := r.canonicalPath(project, verification)
		if !ok || canonicalProject == "" {
			return fixTarget{}, false
		}
		if !r.isInDirectory(r.path.relative(project, absolute)) && !r.isInDirectory(r.path.relative(canonicalProject, absolute)) {
			return fixTarget{}, false
		}
		real, ok := r.canonicalPath(absolute, verification)
		if !ok || real == "" || !r.isInDirectory(r.path.relative(canonicalProject, real)) {
			return fixTarget{}, false
		}
		uriPath := repository.canonical(real)
		// Never publish a replacement against repository internals or a relative URI that can escape.
		if !r.isInDirectory(uriPath) {
			return fixTarget{}, false
		}
		for _, part := range strings.Split(uriPath, "/") {
			if jskit.ToLowerCase(part) == ".git" {
				return fixTarget{}, false
			}
		}
		return fixTarget{path: real, uriPath: uriPath}, true
	}
}

var sourceLineBreak = regexp.MustCompile(`\r?\n`)

func (r *renderer) readSnapshot(file string, verification *fixVerification) *sourceSnapshot {
	if snapshot, ok := verification.snapshots[file]; ok {
		return snapshot
	}
	var snapshot *sourceSnapshot
	try(func() {
		bytes := r.readSource(file, verification)
		if bytes == nil || !utf8.Valid(bytes) {
			return
		}
		text := string(bytes)
		if strings.Contains(text, "\x00") || strings.ContainsAny(text, sourceSeparatorChange) || hasLoneCarriageReturn(text) {
			return
		}
		sum := sha256.Sum256(bytes)
		snapshot = &sourceSnapshot{sha256: hex.EncodeToString(sum[:]), lines: sourceLineBreak.Split(text, -1)}
	})
	verification.snapshots[file] = snapshot
	return snapshot
}

func hasLoneCarriageReturn(text string) bool {
	for index := strings.IndexByte(text, '\r'); index != -1; {
		if index+1 >= len(text) || text[index+1] != '\n' {
			return true
		}
		next := strings.IndexByte(text[index+1:], '\r')
		if next == -1 {
			return false
		}
		index += 1 + next
	}
	return false
}

func isLowSurrogate(units []uint16, index int) bool {
	return index >= 0 && index < len(units) && units[index] >= 0xDC00 && units[index] <= 0xDFFF
}

// changedColumns trims the shared prefix and suffix, in UTF-16 units, without splitting a code point.
func changedColumns(before, after []uint16) (start, beforeEnd, afterEnd int) {
	beforeEnd, afterEnd = len(before), len(after)
	for start < beforeEnd && start < afterEnd && before[start] == after[start] {
		start++
	}
	if isLowSurrogate(before, start) || isLowSurrogate(after, start) {
		start--
	}
	for beforeEnd > start && afterEnd > start && before[beforeEnd-1] == after[afterEnd-1] {
		beforeEnd--
		afterEnd--
	}
	if isLowSurrogate(before, beforeEnd) || isLowSurrogate(after, afterEnd) {
		beforeEnd++
		afterEnd++
	}
	return start, beforeEnd, afterEnd
}

func verifyChange(change jsv.Value, read func(string) *fixSource) (verifiedChange, bool) {
	fields, ok := record(change)
	if !ok {
		return verifiedChange{}, false
	}
	file, fileOK := fields.Get("file").(string)
	line, lineOK := isSafeInteger(fields.Get("line"))
	before, beforeOK := fields.Get("before").(string)
	after, afterOK := fields.Get("after").(string)
	if jsv.Truthy(fields.Get("create")) || !fileOK || file == "" || !lineOK || line < 1 || !beforeOK || before == "" ||
		!afterOK || before == after || strings.ContainsAny(before, lineBreakCharacters) ||
		strings.ContainsAny(after, lineBreakCharacters) || !utf8.ValidString(after) || strings.Contains(after, "\x00") {
		return verifiedChange{}, false
	}
	source := read(file)
	if source == nil || int(line) > len(source.lines) {
		return verifiedChange{}, false
	}
	current := source.lines[int(line)-1]
	if line == 1 && strings.HasPrefix(before, byteOrderMark) != strings.HasPrefix(after, byteOrderMark) {
		return verifiedChange{}, false
	}
	sourceHasBOM := line == 1 && strings.HasPrefix(current, byteOrderMark)
	changeHasBOM := sourceHasBOM && strings.HasPrefix(before, byteOrderMark)
	sourceLine, preimage, replacement := current, before, after
	if sourceHasBOM {
		sourceLine = strings.TrimPrefix(current, byteOrderMark)
	}
	if changeHasBOM {
		preimage = strings.TrimPrefix(before, byteOrderMark)
		replacement = strings.TrimPrefix(after, byteOrderMark)
	}
	if sourceLine != preimage || preimage == "" {
		return verifiedChange{}, false
	}
	preimageUnits := utf16.Encode([]rune(preimage))
	replacementUnits := utf16.Encode([]rune(replacement))
	start, beforeEnd, afterEnd := changedColumns(preimageUnits, replacementUnits)
	return verifiedChange{
		source:      source,
		startLine:   line,
		startColumn: float64(start + 1),
		endColumn:   float64(beforeEnd + 1),
		inserted:    unitsString(replacementUnits[start:afterEnd]),
	}, true
}

// needsFixReview is a fix that must be reviewed or selected explicitly before it is applied.
func needsFixReview(fix *jsv.Object) bool {
	return jsv.Truthy(fix.Get("requiresReview")) || jsv.Truthy(fix.Get("requiresExplicitSelection"))
}

func verifyFix(fix *jsv.Object, read func(string) *fixSource) *verifiedFix {
	if fix == nil {
		return nil
	}
	changes, ok := fix.Array("changes")
	if !ok || len(changes) == 0 || needsFixReview(fix) {
		return nil
	}
	verified := &verifiedFix{description: jsv.Undefined}
	for _, change := range changes {
		checked, ok := verifyChange(change, read)
		if !ok {
			return nil
		}
		verified.changes = append(verified.changes, checked)
	}
	if note, ok := fix.Get("note").(string); ok && note != "" {
		verified.description = text(note)
	}
	return verified
}

func touchedLinesOf(change jsv.Value, targetFor func(string) (fixTarget, bool)) (touchedLines, bool) {
	fields, ok := record(change)
	if !ok {
		return touchedLines{}, false
	}
	file, fileOK := fields.Get("file").(string)
	line, lineOK := isSafeInteger(fields.Get("line"))
	if !fileOK || file == "" || !lineOK || line < 1 {
		return touchedLines{}, false
	}
	before, ok := fields.Get("before").(string)
	if !ok {
		return touchedLines{}, false
	}
	target, ok := targetFor(file)
	if !ok {
		return touchedLines{}, false
	}
	if jsv.Truthy(fields.Get("create")) {
		return touchedLines{file: target.path, first: 1, last: math.Inf(1)}, true
	}
	return touchedLines{file: target.path, first: line, last: line + float64(strings.Count(before, "\n"))}, true
}

func (r *renderer) caseKey(file string) string {
	if r.host.Windows {
		return jskit.ToLowerCase(file)
	}
	return file
}

// verifiedLines are the lines a verified fix replaces; nil when two of its changes overlap on one line. Distinct
// changes within one fix may share a line.
func (r *renderer) verifiedLines(fix *verifiedFix) []touchedLines {
	ordered := append([]verifiedChange(nil), fix.changes...)
	stableSort(ordered, func(left, right verifiedChange) float64 { return left.startColumn - right.startColumn })
	type lineKey struct {
		file string
		line float64
	}
	previous := map[lineKey]verifiedChange{}
	var keys []lineKey
	lines := map[lineKey]touchedLines{}
	for _, change := range ordered {
		file := r.caseKey(change.source.path)
		key := lineKey{file, change.startLine}
		if prior, ok := previous[key]; ok && (prior.startColumn == change.startColumn || prior.endColumn > change.startColumn) {
			return nil
		}
		previous[key] = change
		if _, ok := lines[key]; !ok {
			keys = append(keys, key)
		}
		lines[key] = touchedLines{file: file, first: change.startLine, last: change.startLine}
	}
	touched := make([]touchedLines, len(keys))
	for index, key := range keys {
		touched[index] = lines[key]
	}
	return touched
}

func (r *renderer) proposeFixes(entry Entry, repository *repositoryPath, verification *fixVerification) []fixProposal {
	targetFor := r.targetResolver(entry.Root, entry.repositoryDirectory(), repository, verification)
	read := func(file string) *fixSource {
		target, ok := targetFor(file)
		if !ok {
			return nil
		}
		snapshot := r.readSnapshot(target.path, verification)
		if snapshot == nil {
			return nil
		}
		return &fixSource{fixTarget: target, sourceSnapshot: snapshot}
	}
	findings := entry.findings()
	proposals := make([]fixProposal, len(findings))
	for index, finding := range findings {
		fix, _ := record(finding.Get("fix"))
		verified := verifyFix(fix, read)
		if verified != nil {
			if touched := r.verifiedLines(verified); touched != nil {
				proposals[index] = fixProposal{fix: verified, touched: touched}
				continue
			}
		}
		var changes []any
		if fix != nil {
			changes, _ = fix.Array("changes")
		}
		var touched []touchedLines
		for _, change := range changes {
			if lines, ok := touchedLinesOf(change, targetFor); ok {
				touched = append(touched, lines)
			}
		}
		proposals[index] = fixProposal{touched: touched}
	}
	return proposals
}

// conflictingFixes are the verified fixes whose lines overlap another proposal's, including the preimage lines of
// fixes that need review or cannot be represented in SARIF.
func (r *renderer) conflictingFixes(proposals []fixProposal) map[*verifiedFix]bool {
	type lineRange struct {
		first, last float64
		fix         *verifiedFix
	}
	var files []string
	byFile := map[string][]lineRange{}
	for _, proposal := range proposals {
		for _, touched := range proposal.touched {
			key := r.caseKey(touched.file)
			if _, ok := byFile[key]; !ok {
				files = append(files, key)
			}
			byFile[key] = append(byFile[key], lineRange{touched.first, touched.last, proposal.fix})
		}
	}
	conflicts := map[*verifiedFix]bool{}
	for _, file := range files {
		ranges := byFile[file]
		// Sorted starts make the furthest prior end sufficient to detect an overlap.
		stableSort(ranges, func(left, right lineRange) float64 { return left.first - right.first })
		furthest := ranges[0]
		for _, current := range ranges[1:] {
			overlaps := current.first <= furthest.last
			if overlaps && furthest.fix != nil {
				conflicts[furthest.fix] = true
			}
			if overlaps && current.fix != nil {
				conflicts[current.fix] = true
			}
			if current.last > furthest.last {
				furthest = current
			}
		}
	}
	return conflicts
}
