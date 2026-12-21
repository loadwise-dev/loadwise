package polyglot

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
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
	goGenericMethod          = regexp.MustCompile(`^func[ \t]+\([A-Za-z_]\w*[ \t]+\*?[A-Za-z_]\w*\)[ \t]+[A-Za-z_]\w*(\[([A-Za-z_]\w*)[ \t]+([A-Za-z_]\w*)\])`)
	goGenericMethodCandidate = regexp.MustCompile(`(?m)^func[ \t]+\([A-Za-z_]\w*[ \t]+\*?[A-Za-z_]\w*\)[ \t]+[A-Za-z_]\w*\[[A-Za-z_]\w*[ \t]+[A-Za-z_]\w*\][ \t]*\(`)
	goGenericMethodTail      = regexp.MustCompile(`^[ \t]*\(`)
	goReserved          = wordSet("break default func interface select case defer go map struct chan else goto package " +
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

// utf8Slice is Buffer.toString('utf8', start, end) for valid UTF-8; ok is false where the decoders could differ.
func utf8Slice(source []byte, start int, end int) (string, bool) {
	start, end = max(0, min(start, len(source))), max(0, min(end, len(source)))
	if start > end {
		return "", true
	}
	slice := source[start:end]
	return string(slice), utf8.Valid(slice)
}

func fill(input []byte, value byte, start int, end int) {
	for index := max(0, start); index < min(end, len(input)); index++ {
		input[index] = value
	}
}

func (s *scan) retryCompatibility(rules string, filename string, evidence []*match) ([]*match, error) {
	language := ""
	for _, parsed := range evidence {
		if isSyntaxError(parsed) {
			language = parsed.Language
			break
		}
	}
	if language != "Java" && language != "CSharp" && language != "Php" && grammarGapCandidates[language] == nil {
		return nil, nil
	}
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() {
		return nil, decline("maintainability checks of a rejected file that could not be reread (" + filename + ")")
	}
	if info.Size() > maxComponentSourceBytes {
		return nil, nil
	}
	original, err := os.ReadFile(filename)
	if err != nil || int64(len(original)) != info.Size() {
		return nil, decline("maintainability checks of a rejected file that could not be reread (" + filename + ")")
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
		return withOriginalText(matches, original)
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
	}
	for range maxRetryRounds {
		input, err := applyRewrites(language, pending, source)
		if err != nil || input == nil {
			return nil, err
		}
		matches, err := s.scanInput(inlineRules, input)
		if err != nil || matches == nil {
			return nil, err
		}
		if !containsMatch(matches, isSyntaxError) {
			return withOriginalText(matches, original)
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

func isCandidate(parsed *match) bool { return compatibilityCandidates[parsed.RuleID] }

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

func withOriginalText(matches []*match, original []byte) ([]*match, error) {
	kept := []*match{}
	for _, parsed := range matches {
		text, ok := utf8Slice(original, parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End)
		if !ok {
			return nil, decline("maintainability checks of a retried file with invalid UTF-8")
		}
		parsed.Text = text
		if !isCompatibilityMatch(parsed) {
			kept = append(kept, parsed)
		}
	}
	return kept, nil
}

// applyRewrites returns source with every rewrite the evidence supports, or nil when none applies or the evidence is
// stale.
func applyRewrites(language string, evidence []*match, source []byte) ([]byte, error) {
	input := bytes.Clone(source)
	changed := false
	for _, parsed := range evidence {
		start, end := parsed.Range.ByteOffset.Start, parsed.Range.ByteOffset.End
		text, ok := utf8Slice(source, start, end)
		if !ok {
			return nil, decline("maintainability checks of a retried file with invalid UTF-8")
		}
		if text != parsed.Text {
			return nil, nil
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
	if !changed {
		return nil, nil
	}
	return input, nil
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
			if goTypeOnlyArgument.MatchString(rest) {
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

// maskGoMethodParameter masks a single plain [Name Constraint] method type parameter (Go 1.27) when the parser
// rejected one of those two identifiers.
func maskGoMethodParameter(parsed *match, original []byte, input []byte) bool {
	start := parsed.Range.ByteOffset.Start
	line := start - parsed.Range.Start.Column
	if line < 0 || start-line >= maxRewriteLookaheadBytes {
		return false
	}
	text := latin1(original, line, line+maxRewriteLookaheadBytes)
	signature := goGenericMethod.FindStringSubmatch(text)
	if signature == nil || !goGenericMethodTail.MatchString(text[len(signature[0]):]) {
		return false
	}
	name, constraint := signature[2], signature[3]
	if goReserved[name] || goReserved[constraint] {
		return false
	}
	end := line + runeCount(signature[0])
	begin := end - runeCount(signature[1])
	if !(start == begin+1 && parsed.Text == name) && !(start == end-1-runeCount(constraint) && parsed.Text == constraint) {
		return false
	}
	fill(input, ' ', begin, end)
	return true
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

// maskPhpTemplate reads a PHP template as plain PHP, keeping every line and byte offset; nil when the file has no
// inline text to mask.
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
				index = phpStringEnd(source, index)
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
	command := exec.Command(s.binary, "scan", "--config", s.config, "--inline-rules", inlineRules, "--custom-languages",
		"ignore", "--json=stream", "--stdin")
	command.Stdin = bytes.NewReader(input)
	command.Stderr = io.Discard
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, decline("maintainability checks of non-JavaScript sources: could not start ast-grep (" + err.Error() + ")")
	}
	matches := []*match{}
	var parseErr error
	reader := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if parseErr == nil && strings.HasPrefix(jskit.TrimStart(line), "{") {
			parsed := &match{}
			if err := json.Unmarshal([]byte(line), parsed); err != nil || parsed.Range.Start == nil {
				parseErr = decline("maintainability checks of non-JavaScript sources: ast-grep returned an unreadable match")
			} else {
				matches = append(matches, parsed)
			}
		}
		if readErr != nil {
			break
		}
	}
	waitErr := command.Wait()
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
// eliminating per-file process spawn overhead on Windows. Returns nil, nil when ast-grep exits non-zero.
func (s *scan) scanBatchTemp(inlineRules string, keys []string, inputs map[string][]byte) (map[string][]*match, error) {
	tmpDir, err := os.MkdirTemp("", "loadwise-polyglot-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	keyByName := make(map[string]string, len(keys))
	names := make([]string, 0, len(keys))
	for i, key := range keys {
		ext := extname(key)
		name := strconv.Itoa(i) + ext
		if err := os.WriteFile(filepath.Join(tmpDir, name), inputs[key], 0o600); err != nil {
			return nil, err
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
		command := exec.Command(s.binary, append(append([]string{}, baseArgs...), chunk...)...)
		command.Dir = tmpDir
		command.Stderr = io.Discard
		stdout, err := command.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := command.Start(); err != nil {
			return nil, decline("maintainability checks of non-JavaScript sources: could not start ast-grep (" + err.Error() + ")")
		}
		var parseErr error
		reader := bufio.NewReaderSize(stdout, 1<<20)
		for {
			line, readErr := reader.ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if parseErr == nil && strings.HasPrefix(jskit.TrimStart(line), "{") {
				parsed := &match{}
				if err := json.Unmarshal([]byte(line), parsed); err != nil || parsed.Range.Start == nil {
					parseErr = decline("maintainability checks of non-JavaScript sources: ast-grep returned an unreadable match")
				} else {
					base := filepath.Base(parsed.File)
					if key, ok := keyByName[base]; ok {
						results[key] = append(results[key], parsed)
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		waitErr := command.Wait()
		if parseErr != nil {
			return nil, parseErr
		}
		if waitErr != nil {
			if _, exited := waitErr.(*exec.ExitError); exited {
				return nil, nil
			}
			return nil, waitErr
		}
	}
	return results, nil
}

// retryCompatibilityBatch runs compatibility retries for a group of files in one language using
// batched ast-grep invocations per phase/round, matching retryCompatibility semantics.
func (s *scan) retryCompatibilityBatch(rules string, jobs []compatRetryJob) map[string]retryResult {
	out := make(map[string]retryResult, len(jobs))
	type state struct {
		job      compatRetryJob
		language string
		original []byte
		source   []byte
		pending  []*match
	}
	var states []*state
	var phpKeys []string
	phpInputs := map[string][]byte{}
	var probeKeys []string
	probeInputs := map[string][]byte{}
	probeRule := ""
	batchLang := ""
	var fallback []compatRetryJob

	for _, job := range jobs {
		language := ""
		for _, parsed := range job.evidence {
			if isSyntaxError(parsed) {
				language = parsed.Language
				break
			}
		}
		if language != "Java" && language != "CSharp" && language != "Php" && grammarGapCandidates[language] == nil {
			out[job.file] = retryResult{}
			continue
		}
		info, err := os.Stat(job.filename)
		if err != nil || !info.Mode().IsRegular() {
			out[job.file] = retryResult{err: decline("maintainability checks of a rejected file that could not be reread (" + job.filename + ")")}
			continue
		}
		if info.Size() > maxComponentSourceBytes {
			out[job.file] = retryResult{}
			continue
		}
		original, err := os.ReadFile(job.filename)
		if err != nil || int64(len(original)) != info.Size() {
			out[job.file] = retryResult{err: decline("maintainability checks of a rejected file that could not be reread (" + job.filename + ")")}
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
			states = append(states, &state{job: job, language: language, original: original})
			phpKeys = append(phpKeys, job.file)
			phpInputs[job.file] = input
			continue
		}
		st := &state{job: job, language: language, original: original, source: original, pending: job.evidence}
		if candidate := grammarGapCandidates[language]; candidate != nil && !containsMatch(job.evidence, isCandidate) {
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
					out[job.file] = retryResult{}
					continue
				}
			} else {
				if probeRule == "" {
					probeBytes, _ := json.Marshal(map[string]any{"id": candidate["id"], "rule": candidate["rule"], "language": language,
						"severity": "hint", "message": candidateMessage})
					probeRule = string(probeBytes)
				}
				probeKeys = append(probeKeys, job.file)
				probeInputs[job.file] = original
			}
		}
		states = append(states, st)
	}

	if len(phpKeys) > 0 {
		batched, err := s.scanBatchTemp(rules, phpKeys, phpInputs)
		if err != nil {
			for _, st := range states {
				out[st.job.file] = retryResult{err: err}
			}
		} else if batched == nil {
			for _, st := range states {
				m, e := s.retryCompatibility(rules, st.job.filename, st.job.evidence)
				out[st.job.file] = retryResult{matches: m, err: e}
			}
		} else {
			for _, st := range states {
				matches := batched[st.job.file]
				if matches == nil || containsMatch(matches, isSyntaxError) {
					out[st.job.file] = retryResult{}
					continue
				}
				kept, e := withOriginalText(matches, st.original)
				out[st.job.file] = retryResult{matches: kept, err: e}
			}
		}
		for _, job := range fallback {
			m, e := s.retryCompatibility(rules, job.filename, job.evidence)
			out[job.file] = retryResult{matches: m, err: e}
		}
		return out
	}

	if len(probeKeys) > 0 {
		probed, err := s.scanBatchTemp(probeRule, probeKeys, probeInputs)
		if err != nil {
			for _, st := range states {
				out[st.job.file] = retryResult{err: err}
			}
			for _, job := range fallback {
				m, e := s.retryCompatibility(rules, job.filename, job.evidence)
				out[job.file] = retryResult{matches: m, err: e}
			}
			return out
		}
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
		states = active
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
		var nextStates []*state
		for _, st := range states {
			input, err := applyRewrites(st.language, st.pending, st.source)
			if err != nil {
				out[st.job.file] = retryResult{err: err}
				continue
			}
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
		batched, err := s.scanBatchTemp(inlineRules, roundKeys, roundInputs)
		if err != nil {
			for _, st := range nextStates {
				out[st.job.file] = retryResult{err: err}
			}
			break
		}
		if batched == nil {
			// Batch exited non-zero; fall back per file for exact semantics.
			for _, st := range nextStates {
				m, e := s.retryCompatibility(rules, st.job.filename, st.job.evidence)
				out[st.job.file] = retryResult{matches: m, err: e}
			}
			break
		}
		states = states[:0]
		for _, st := range nextStates {
			matches := batched[st.job.file]
			if matches == nil {
				out[st.job.file] = retryResult{}
				continue
			}
			if !containsMatch(matches, isSyntaxError) {
				kept, e := withOriginalText(matches, st.original)
				out[st.job.file] = retryResult{matches: kept, err: e}
				continue
			}
			st.pending = st.pending[:0:0]
			for _, parsed := range matches {
				if isCompatibilityMatch(parsed) {
					st.pending = append(st.pending, parsed)
				}
			}
			states = append(states, st)
		}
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
