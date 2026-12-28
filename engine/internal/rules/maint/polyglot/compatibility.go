package polyglot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// This file is retryCompatibility of lib/shared/analysis/polyglot-compatibility.ts: a file a bundled parser rejects is
// rescanned from stdin with same-length rewrites that give the tree the shape a newer language version gives it.

const (
	maxComponentSourceBytes    = 1 << 20
	maxAssignmentLookaheadByte = 64
	maxRewriteLookaheadBytes   = 256
	maxRetryRounds             = 4
	csharpCandidateID          = "csharp-conditional-access-in-error"
	goNewCandidateID           = "go-new-call-candidate"
	kotlinAnnotatedTypeID      = "kotlin-annotated-function-type-candidate"
	cTypeofCandidateID         = "c-typeof-address-candidate"
	candidateMessage           = "Candidate for grammar compatibility."
)

// latin1Space is JavaScript's \s over a latin1-decoded buffer.
const latin1Space = `[\t\n\v\f\r \x{a0}]`

var (
	javaAnnotatedVarargs = regexp.MustCompile(`^([\w$.]+(?:<[^()<>{};]+>)?(?:\[\])?` + jsSpace + `+)@([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)`)
	javaVarargsTail      = regexp.MustCompile(`^` + jsSpace + `+\.\.\.` + jsSpace + `+[A-Za-z_$][\w$]*$`)
	javaReservedWords    = wordSet("abstract assert boolean break byte case catch char class const continue default do " +
		"double else enum extends final finally float for goto if implements import instanceof int interface long native " +
		"new package private protected public return short static strictfp super switch synchronized this throw throws " +
		"transient try void volatile while true false null _")
	csharpConditionalMember = regexp.MustCompile(`^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*\?\.[A-Za-z_]\w*$`)
	goNewCallOpen           = regexp.MustCompile(`^` + latin1Space + `*\(`)
	goTypeOnlyArgument      = regexp.MustCompile(`^(?:\[|<-|(?:map|chan|func|struct|interface)\b)`)
	kotlinAnnotationName    = regexp.MustCompile(`^@[A-Za-z_][\w.]*`)
	cTypeofAddress          = regexp.MustCompile(`^(` + latin1Space + `*\(` + latin1Space + `*)&` + latin1Space + `*[A-Za-z_]\w*` +
		latin1Space + `*\)`)
	goReserved = wordSet("break default func interface select case defer go map struct chan else goto package " +
		"switch const fallthrough if range type continue for import return var")
	assignmentFollows = regexp.MustCompile(`^` + latin1Space + `*=`)
)

var grammarGapCandidates = map[string]map[string]any{
	"Go":     {"id": goNewCandidateID, "rule": map[string]any{"kind": "identifier", "regex": "^new$"}},
	"Kotlin": {"id": kotlinAnnotatedTypeID, "rule": map[string]any{"kind": "annotation", "regex": `^@[A-Za-z_][\w.]*\s+\(`}},
	"C":      {"id": cTypeofCandidateID, "rule": map[string]any{"kind": "identifier", "regex": "^(?:__typeof__|__typeof|typeof)$"}},
}

const csharpMissingAssignmentValue = `{"id":"polyglot-parse-error-csharp-missing-rhs","language":"CSharp",` +
	`"severity":"warning","message":"The assignment is missing its right-hand expression.",` +
	`"rule":{"kind":"assignment_expression","not":{"has":{"field":"right","regex":"\\S"}}}}`

// A missing operand can produce a zero-width identifier instead of an ERROR node.
const cppMissingIdentifier = `{"id":"polyglot-parse-error-cpp-missing-name","language":"Cpp",` +
	`"severity":"warning","message":"The expression is missing an identifier.",` +
	`"rule":{"kind":"identifier","regex":"^$"}}`

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Split(words, " ") {
		set[word] = true
	}
	return set
}

// latin1 is Buffer.toString('latin1'): one character per byte.
func latin1(source []byte, start int, end int) string {
	end = min(end, len(source))
	if start >= end {
		return ""
	}
	var builder strings.Builder
	for _, value := range source[start:end] {
		builder.WriteRune(rune(value))
	}
	return builder.String()
}

func runeCount(text string) int { return utf8.RuneCountInString(text) }

// utf8Slice is Buffer.toString('utf8', start, end). ast-grep reports matches only in valid UTF-8 files, at the offsets
// of tokens, so the slice needs no replacement characters.
func utf8Slice(source []byte, start int, end int) string {
	start, end = max(0, min(start, len(source))), max(0, min(end, len(source)))
	if start > end {
		return ""
	}
	return string(source[start:end])
}

func fill(input []byte, value byte, start int, end int) {
	for index := max(0, start); index < min(end, len(input)); index++ {
		input[index] = value
	}
}

// readRetrySource is readBoundedSourceBytes: nil for a file over the size limit, which keeps its parse error.
func readRetrySource(filename string, language string) ([]byte, error) {
	info, err := observed.Stat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(language + " source is not a regular file")
	}
	if info.Size() > maxComponentSourceBytes {
		return nil, nil
	}
	source, err := observed.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	if int64(len(source)) != info.Size() {
		return nil, errors.New(language + " source changed size while being read")
	}
	return source, nil
}

func retryLanguage(evidence []*match) string {
	for _, parsed := range evidence {
		if !isSyntaxError(parsed) {
			continue
		}
		switch parsed.Language {
		case "Cpp", "Java", "CSharp", "Php":
			return parsed.Language
		default:
			if grammarGapCandidates[parsed.Language] != nil {
				return parsed.Language
			}
		}
	}
	return ""
}

func (s *scan) retryCompatibility(rules string, filename string, evidence []*match) ([]*match, error) {
	language := retryLanguage(evidence)
	if language == "" {
		return nil, nil
	}
	original, err := readRetrySource(filename, language)
	if err != nil || original == nil {
		return nil, err
	}
	if language == "Php" {
		input := maskPhpTemplate(original)
		if input == nil {
			return nil, nil
		}
		matches, err := s.scanInput(rules, input)
		if err != nil || matches == nil || containsMatch(matches, isSyntaxError) {
			return nil, err
		}
		return withOriginalText(matches, original), nil
	}
	source := original
	pending := evidence
	if candidate := grammarGapCandidates[language]; candidate != nil && !containsMatch(evidence, isCandidate) {
		skipProbe := false
		switch language {
		case "Go":
			skipProbe = !hasGoNewCallCandidate(original)
		case "Kotlin":
			skipProbe = !bytes.Contains(original, []byte("@"))
		case "C":
			skipProbe = !bytes.Contains(original, []byte("typeof"))
		}
		if skipProbe {
			if language != "Go" || !goGenericMethodCandidate.Match(original) {
				return nil, nil
			}
		} else {
			probe, _ := json.Marshal(map[string]any{"id": candidate["id"], "rule": candidate["rule"], "language": language,
				"severity": "hint", "message": candidateMessage})
			probed, err := s.scanInput(string(probe), original)
			if err != nil || probed == nil || (len(probed) == 0 && language != "Go") {
				return nil, err
			}
			pending = append(append([]*match{}, evidence...), probed...)
		}
	}
	inlineRules := rules
	if language == "CSharp" {
		inlineRules += "\n---\n" + csharpMissingAssignmentValue
	} else if language == "Cpp" {
		inlineRules += "\n---\n" + cppMissingIdentifier
	}
	for range maxRetryRounds {
		input := applyRewrites(language, pending, source)
		if input == nil {
			return nil, nil
		}
		matches, err := s.scanInput(inlineRules, input)
		if err != nil || matches == nil {
			return nil, err
		}
		if !containsMatch(matches, isSyntaxError) {
			return withOriginalText(matches, original), nil
		}
		source = input
		pending = pending[:0:0]
		for _, parsed := range matches {
			if isCompatibilityMatch(parsed) {
				pending = append(pending, parsed)
			}
		}
	}
	return nil, nil
}

func isCandidate(parsed *match) bool {
	return compatibilityCandidates[parsed.RuleID] || (parsed.Language == "C" && windowsConventionError(parsed))
}

// hasGoNewCallCandidate checks whether original contains a standalone `new` identifier followed by
// optional latin1 whitespace and `(`. Without one, goNewCandidateID can never rewrite the file.
func hasGoNewCallCandidate(original []byte) bool {
	for offset := 0; offset < len(original); {
		idx := bytes.Index(original[offset:], []byte("new"))
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + 3
		offset = start + 1
		if start > 0 {
			prev := original[start-1]
			if prev == '_' || (prev >= '0' && prev <= '9') || (prev|0x20 >= 'a' && prev|0x20 <= 'z') {
				continue
			}
		}
		i := end
		for i < len(original) {
			b := original[i]
			if b == ' ' || (b >= '\t' && b <= '\r') {
				i++
				continue
			}
			if b == 0xa0 {
				i++
				continue
			}
			if b == 0xc2 && i+1 < len(original) && original[i+1] == 0xa0 {
				i += 2
				continue
			}
			break
		}
		if i < len(original) && original[i] == '(' {
			return true
		}
	}
	return false
}

func withOriginalText(matches []*match, original []byte) []*match {
	kept := []*match{}
	for _, parsed := range matches {
		parsed.Text = utf8Slice(original, parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End)
		if !isCompatibilityMatch(parsed) {
			kept = append(kept, parsed)
		}
	}
	return kept
}

// applyRewrites returns source with every rewrite the evidence supports, or nil when none applies or the evidence is
// stale.
func applyRewrites(language string, evidence []*match, source []byte) []byte {
	if language == "Cpp" {
		return maskCppGrammarGaps(evidence, source)
	}
	if language == "C" && containsMatch(evidence, windowsConventionError) {
		return maskWindowsCallingConvention(evidence, source)
	}
	input := bytes.Clone(source)
	changed := false
	for _, parsed := range evidence {
		start, end := parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End
		if utf8Slice(source, start, end) != parsed.Text {
			return nil
		}
		if rewriteGrammarGap(parsed, source, input) {
			changed = true
		}
		if language == "Go" && isSyntaxError(parsed) && maskGoMethodParameter(parsed, source, input) {
			changed = true
		}
		if language == "Java" && isSyntaxError(parsed) {
			annotation := javaAnnotatedVarargs.FindStringSubmatch(parsed.Text)
			if annotation == nil || !javaVarargsTail.MatchString(parsed.Text[len(annotation[0]):]) {
				continue
			}
			reserved := false
			for _, name := range strings.Split(annotation[2], ".") {
				reserved = reserved || javaReservedWords[name]
			}
			if reserved {
				continue
			}
			offset := start + len(annotation[1])
			fill(input, ' ', offset, offset+len(annotation[2])+1)
			changed = true
		}
		if parsed.RuleID == csharpCandidateID && csharpConditionalMember.MatchString(parsed.Text) {
			following := latin1(source, end, end+maxAssignmentLookaheadByte)
			assignment := assignmentFollows.FindString(following)
			if assignment == "" {
				continue
			}
			if next := following[len(assignment):]; strings.HasPrefix(next, "=") || strings.HasPrefix(next, ">") {
				continue
			}
			input[start+strings.IndexByte(parsed.Text, '?')] = ' '
			changed = true
		}
	}
	if language == "CSharp" && containsMatch(evidence, isSyntaxError) && maskCSharpAntiConstraints(source, input) {
		changed = true
	}
	if !changed {
		return nil
	}
	return input
}

// rewriteGrammarGap rewrites one grammar-gap candidate in place, keeping every byte offset.
func rewriteGrammarGap(parsed *match, original []byte, input []byte) bool {
	start, end := parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End
	following := latin1(original, end, end+maxRewriteLookaheadBytes)
	switch parsed.RuleID {
	case goNewCandidateID:
		open := goNewCallOpen.FindString(following)
		if open == "" {
			return false
		}
		rest := following[len(open):]
		if first, _ := utf8.DecodeRuneInString(rest); rest == "" || !isLatin1Space(first) {
			if goTypeOnlyArgument.MatchString(rest) && !goSliceLiteralArgument.MatchString(rest) {
				return false
			}
		}
		input[end-1] = '_'
		return true
	case kotlinAnnotatedTypeID:
		name := kotlinAnnotationName.FindString(parsed.Text)
		if name == "" {
			return false
		}
		fill(input, ' ', start, start+len(name))
		return true
	case cTypeofCandidateID:
		address := cTypeofAddress.FindStringSubmatch(following)
		if address == nil {
			return false
		}
		input[end+runeCount(address[1])] = ' '
		return true
	}
	return false
}

func isLatin1Space(character rune) bool {
	return character == ' ' || (character >= '\t' && character <= '\r') || character == 0xa0
}

func isASCIIWhitespace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r' || value == '\f'
}

func isPHPIdentifierByte(value byte) bool {
	return value == '_' || value >= 0x80 || (value >= '0' && value <= '9') || (value|0x20 >= 'a' && value|0x20 <= 'z')
}

func isPHPIdentifierStart(value byte) bool {
	return value == '_' || value >= 0x80 || (value|0x20 >= 'a' && value|0x20 <= 'z')
}

// The PHP parser mistakes the leading name in e123::run() or e123\Model::class for a number.
func isPHPExponentClass(source []byte, start int) bool {
	if start > 0 {
		previous := source[start-1]
		if isPHPIdentifierByte(previous) || previous == '$' || previous == '\\' {
			return false
		}
	}
	end := start + 1
	for end < len(source) && source[end] >= '0' && source[end] <= '9' {
		end++
	}
	if end == start+1 {
		return false
	}
	for end+1 < len(source) && source[end] == '\\' && isPHPIdentifierStart(source[end+1]) {
		end += 2
		for end < len(source) && isPHPIdentifierByte(source[end]) {
			end++
		}
	}
	return bytes.HasPrefix(source[end:], []byte("::"))
}

func indexFrom(source []byte, search string, from int) int {
	if from > len(source) {
		return -1
	}
	index := bytes.Index(source[from:], []byte(search))
	if index < 0 {
		return -1
	}
	return from + index
}

func isPHPOpenTag(source []byte, open int) bool {
	if open+5 > len(source) || !strings.EqualFold(string(source[open:open+5]), "<?php") {
		return false
	}
	return open+5 == len(source) || isLatin1Space(rune(source[open+5]))
}

// phpStringEnd is the offset after a quoted PHP string that opens at start, or the source length when it never closes.
func phpStringEnd(source []byte, start int) int {
	quote := source[start]
	for index := start + 1; index < len(source); index++ {
		if source[index] == '\\' {
			index++
		} else if source[index] == quote {
			return index + 1
		}
	}
	return len(source)
}

// phpHeredocStart is /^<<<[ \t]*(["']?)(identifier)\1\r?\n/ over the next 256 bytes: the match length and identifier.
func phpHeredocStart(source []byte, index int) (int, string) {
	window := source[index:min(len(source), index+maxRewriteLookaheadBytes)]
	at := 3
	for at < len(window) && (window[at] == ' ' || window[at] == '\t') {
		at++
	}
	var quote byte
	if at < len(window) && (window[at] == '"' || window[at] == '\'') {
		quote = window[at]
		at++
	}
	if at >= len(window) || !isPHPIdentifierStart(window[at]) {
		return 0, ""
	}
	nameStart := at
	for at < len(window) && isPHPIdentifierByte(window[at]) {
		at++
	}
	identifier := string(window[nameStart:at])
	if quote != 0 {
		if at >= len(window) || window[at] != quote {
			return 0, ""
		}
		at++
	}
	if at < len(window) && window[at] == '\r' {
		at++
	}
	if at >= len(window) || window[at] != '\n' {
		return 0, ""
	}
	return at + 1, identifier
}

// phpHeredocEnd is the offset after the closing identifier of a heredoc whose body starts at body, or the length.
func phpHeredocEnd(source []byte, body int, identifier string) int {
	for line := body; line < len(source); {
		start := line
		for start < len(source) && (source[start] == ' ' || source[start] == '\t') {
			start++
		}
		end := start + len(identifier)
		if bytes.HasPrefix(source[start:], []byte(identifier)) && (end >= len(source) || !isPHPIdentifierByte(source[end])) {
			return end
		}
		newline := indexFrom(source, "\n", line)
		if newline == -1 {
			break
		}
		line = newline + 1
	}
	return len(source)
}

// maskPhpTemplate reads a PHP template as plain PHP, keeping every line and byte offset.
func maskPhpTemplate(source []byte) []byte {
	input := bytes.Clone(source)
	masked := false
	blank := func(start int, end int) {
		for at := start; at < end; at++ {
			if input[at] != '\n' && input[at] != '\r' {
				input[at] = ' '
			}
		}
	}
	at := func(index int) byte {
		if index < len(source) {
			return source[index]
		}
		return 0
	}
	index := 0
	for index < len(source) {
		open := indexFrom(source, "<?", index)
		for open != -1 && at(open+2) != '=' && !isPHPOpenTag(source, open) {
			open = indexFrom(source, "<?", open+2)
		}
		textEnd := len(source)
		if open != -1 {
			textEnd = open
		}
		for _, value := range source[index:textEnd] {
			if !isASCIIWhitespace(value) {
				masked = true
				break
			}
		}
		codeStart := len(source)
		if open != -1 {
			codeStart = open + 5
			if at(open+2) == '=' {
				codeStart = open + 3
			}
		}
		blank(index, codeStart)
		index = codeStart
	code:
		for index < len(source) {
			character := source[index]
			switch {
			case character == '\'' || character == '"' || character == '`':
				end := phpStringEnd(source, index)
				if maskPHPStringNuls(input[index:end]) {
					masked = true
				}
				index = end
			case character == '/' && at(index+1) == '*':
				if close := indexFrom(source, "*/", index+2); close == -1 {
					index = len(source)
				} else {
					index = close + 2
				}
			case (character == '/' && at(index+1) == '/') || (character == '#' && at(index+1) != '['):
				lineEnd := indexFrom(source, "\n", index)
				if lineEnd == -1 {
					lineEnd = len(source)
				}
				closeInLine := bytes.Index(source[index:lineEnd], []byte("?>"))
				if closeInLine == -1 {
					index = lineEnd
					continue
				}
				blank(index, index+closeInLine)
				index += closeInLine
			case character == '<' && bytes.HasPrefix(source[index:], []byte("<<<")):
				if length, identifier := phpHeredocStart(source, index); length > 0 {
					index = phpHeredocEnd(source, index+length, identifier)
				} else {
					index += 3
				}
			case (character == 'e' || character == 'E') && isPHPExponentClass(source, index):
				input[index] = '_'
				masked = true
				index++
			case character == '?' && at(index+1) == '>':
				input[index] = ';'
				input[index+1] = ' '
				masked = true
				index += 2
				break code
			default:
				index++
			}
		}
	}
	if !masked {
		return nil
	}
	return input
}

// scanInput rescans one rewritten file from stdin; nil matches when ast-grep exits with an error.
func (s *scan) scanInput(inlineRules string, input []byte) ([]*match, error) {
	command := exec.CommandContext(s.ctx, s.binary, "scan", "--config", s.config, "--inline-rules", inlineRules, "--custom-languages",
		"ignore", "--json=stream", "--stdin")
	command.Stdin = bytes.NewReader(input)
	command.Stderr = io.Discard
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := s.start(command); err != nil {
		return nil, newStartError(s.binary, err)
	}
	matches := []*match{}
	parseErr := readMatches(stdout, func(parsed *match) error {
		matches = append(matches, parsed)
		return nil
	})
	waitErr := finish(command)
	if parseErr != nil {
		return nil, parseErr
	}
	if waitErr != nil {
		if _, exited := waitErr.(*exec.ExitError); exited {
			return nil, nil
		}
		return nil, waitErr
	}
	return matches, nil
}

type compatRetryJob struct {
	file     string
	filename string
	evidence []*match
}

// scanBatchTemp scans multiple rewritten in-memory files with a single ast-grep process per chunk,
// eliminating per-file process spawn overhead on Windows. Returns nil after any failure, such as an unwritable temporary
// folder: the caller then rescans each file from stdin, as the JavaScript does, and reports what fails there.
func (s *scan) scanBatchTemp(inlineRules string, keys []string, inputs map[string][]byte) map[string][]*match {
	tmpDir, err := os.MkdirTemp("", "loadwise-polyglot-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)

	keyByName := make(map[string]string, len(keys))
	names := make([]string, 0, len(keys))
	for i, key := range keys {
		ext := jskit.NodeExtname(key)
		name := strconv.Itoa(i) + ext
		if err := os.WriteFile(filepath.Join(tmpDir, name), inputs[key], 0o600); err != nil {
			return nil
		}
		keyByName[name] = key
		names = append(names, name)
	}

	results := make(map[string][]*match, len(keys))
	for _, key := range keys {
		results[key] = []*match{}
	}
	baseArgs := []string{"scan", "--config", s.config, "--inline-rules", inlineRules, "--custom-languages",
		"ignore", "--json=stream", "--"}
	used := 0
	for _, arg := range append([]string{s.binary}, baseArgs...) {
		used += jskit.Length(arg)*2 + 3
	}
	budget := maxCommandUnits - used
	for start := 0; start < len(names); {
		end := start
		current := 0
		for end < len(names) && end-start < maxFilesPerBatch {
			units := jskit.Length(names[end])*2 + 3
			if end > start && current+units > budget {
				break
			}
			current += units
			end++
		}
		chunk := names[start:end]
		start = end
		command := exec.CommandContext(s.ctx, s.binary, append(append([]string{}, baseArgs...), chunk...)...)
		command.Dir = tmpDir
		command.Stderr = io.Discard
		stdout, err := command.StdoutPipe()
		if err != nil {
			return nil
		}
		if err := s.start(command); err != nil {
			return nil
		}
		parseErr := readMatches(stdout, func(parsed *match) error {
			if key, ok := keyByName[filepath.Base(parsed.File)]; ok {
				results[key] = append(results[key], parsed)
			}
			return nil
		})
		waitErr := finish(command)
		if parseErr != nil || waitErr != nil {
			return nil
		}
	}
	return results
}

// compatState is one file on its way through the batched retry rounds.
type compatState struct {
	job      compatRetryJob
	language string
	original []byte
	source   []byte
	pending  []*match
}

// probePlan says whether a file needs the grammar-gap probe first. keep is false when no candidate can be in it, so
// there is nothing left to retry.
func probePlan(language string, evidence []*match, original []byte) (probe bool, keep bool) {
	if grammarGapCandidates[language] == nil || containsMatch(evidence, isCandidate) {
		return false, true
	}
	skipProbe := false
	switch language {
	case "Go":
		skipProbe = !hasGoNewCallCandidate(original)
	case "Kotlin":
		skipProbe = !bytes.Contains(original, []byte("@"))
	case "C":
		skipProbe = !bytes.Contains(original, []byte("typeof"))
	}
	if !skipProbe {
		return true, true
	}
	return false, language == "Go" && goGenericMethodCandidate.Match(original)
}

func recordPhpRetries(states []*compatState, batched map[string][]*match, out map[string]retryResult) {
	for _, st := range states {
		matches := batched[st.job.file]
		if matches == nil || containsMatch(matches, isSyntaxError) {
			out[st.job.file] = retryResult{}
			continue
		}
		out[st.job.file] = retryResult{matches: withOriginalText(matches, st.original)}
	}
}

// mergeProbeMatches adds what the probe found to each probed file and drops the files where it found nothing.
func mergeProbeMatches(states []*compatState, probeInputs map[string][]byte, probed map[string][]*match, out map[string]retryResult) []*compatState {
	active := states[:0]
	for _, st := range states {
		if _, wasProbed := probeInputs[st.job.file]; wasProbed {
			p := probed[st.job.file]
			if p == nil || (len(p) == 0 && st.language != "Go") {
				out[st.job.file] = retryResult{}
				continue
			}
			st.pending = append(append([]*match{}, st.pending...), p...)
		}
		active = append(active, st)
	}
	return active
}

// settleRound records the files one rewrite round finished and appends to unsettled those that need another.
func settleRound(unsettled []*compatState, round []*compatState, batched map[string][]*match, out map[string]retryResult) []*compatState {
	for _, st := range round {
		matches := batched[st.job.file]
		if matches == nil {
			out[st.job.file] = retryResult{}
			continue
		}
		if !containsMatch(matches, isSyntaxError) {
			out[st.job.file] = retryResult{matches: withOriginalText(matches, st.original)}
			continue
		}
		st.pending = st.pending[:0:0]
		for _, parsed := range matches {
			if isCompatibilityMatch(parsed) {
				st.pending = append(st.pending, parsed)
			}
		}
		unsettled = append(unsettled, st)
	}
	return unsettled
}

// retryCompatibilityBatch runs compatibility retries for a group of files in one language using
// batched ast-grep invocations per phase/round, matching retryCompatibility semantics.
func (s *scan) retryCompatibilityBatch(rules string, jobs []compatRetryJob) map[string]retryResult {
	out := make(map[string]retryResult, len(jobs))
	var states []*compatState
	var phpKeys []string
	phpInputs := map[string][]byte{}
	var probeKeys []string
	probeInputs := map[string][]byte{}
	probeRule := ""
	batchLang := ""
	var fallback []compatRetryJob

	for _, job := range jobs {
		language := retryLanguage(job.evidence)
		if language == "Cpp" {
			// Retrying from stdin keeps C++ headers on the C++ parser, even for .h files.
			fallback = append(fallback, job)
			continue
		}
		if language == "" {
			out[job.file] = retryResult{}
			continue
		}
		original, err := readRetrySource(job.filename, language)
		if err != nil || original == nil {
			out[job.file] = retryResult{err: err}
			continue
		}
		if batchLang == "" {
			batchLang = language
		} else if batchLang != language {
			fallback = append(fallback, job)
			continue
		}
		if language == "Php" {
			input := maskPhpTemplate(original)
			if input == nil {
				out[job.file] = retryResult{}
				continue
			}
			states = append(states, &compatState{job: job, language: language, original: original})
			phpKeys = append(phpKeys, job.file)
			phpInputs[job.file] = input
			continue
		}
		probe, keep := probePlan(language, job.evidence, original)
		if !keep {
			out[job.file] = retryResult{}
			continue
		}
		if probe {
			if probeRule == "" {
				candidate := grammarGapCandidates[language]
				probeBytes, _ := json.Marshal(map[string]any{"id": candidate["id"], "rule": candidate["rule"], "language": language,
					"severity": "hint", "message": candidateMessage})
				probeRule = string(probeBytes)
			}
			probeKeys = append(probeKeys, job.file)
			probeInputs[job.file] = original
		}
		st := &compatState{job: job, language: language, original: original, source: original, pending: job.evidence}
		states = append(states, st)
	}

	if len(phpKeys) > 0 {
		batched := s.scanBatchTemp(rules, phpKeys, phpInputs)
		if batched == nil {
			for _, st := range states {
				m, e := s.retryCompatibility(rules, st.job.filename, st.job.evidence)
				out[st.job.file] = retryResult{matches: m, err: e}
			}
		} else {
			recordPhpRetries(states, batched, out)
		}
		for _, job := range fallback {
			m, e := s.retryCompatibility(rules, job.filename, job.evidence)
			out[job.file] = retryResult{matches: m, err: e}
		}
		return out
	}

	if len(probeKeys) > 0 {
		probed := s.scanBatchTemp(probeRule, probeKeys, probeInputs)
		if probed == nil {
			for _, st := range states {
				m, e := s.retryCompatibility(rules, st.job.filename, st.job.evidence)
				out[st.job.file] = retryResult{matches: m, err: e}
			}
			for _, job := range fallback {
				m, e := s.retryCompatibility(rules, job.filename, job.evidence)
				out[job.file] = retryResult{matches: m, err: e}
			}
			return out
		}
		states = mergeProbeMatches(states, probeInputs, probed, out)
	}

	inlineRules := rules
	if batchLang == "CSharp" {
		inlineRules += "\n---\n" + csharpMissingAssignmentValue
	}
	for range maxRetryRounds {
		if len(states) == 0 {
			break
		}
		var roundKeys []string
		roundInputs := map[string][]byte{}
		var nextStates []*compatState
		for _, st := range states {
			input := applyRewrites(st.language, st.pending, st.source)
			if input == nil {
				out[st.job.file] = retryResult{}
				continue
			}
			roundKeys = append(roundKeys, st.job.file)
			roundInputs[st.job.file] = input
			st.source = input
			nextStates = append(nextStates, st)
		}
		if len(roundKeys) == 0 {
			break
		}
		batched := s.scanBatchTemp(inlineRules, roundKeys, roundInputs)
		if batched == nil {
			// The batch failed; fall back per file for exact semantics.
			for _, st := range nextStates {
				m, e := s.retryCompatibility(rules, st.job.filename, st.job.evidence)
				out[st.job.file] = retryResult{matches: m, err: e}
			}
			break
		}
		states = settleRound(states[:0], nextStates, batched, out)
	}
	for _, st := range states {
		if _, done := out[st.job.file]; !done {
			out[st.job.file] = retryResult{}
		}
	}
	for _, job := range fallback {
		m, e := s.retryCompatibility(rules, job.filename, job.evidence)
		out[job.file] = retryResult{matches: m, err: e}
	}
	return out
}
