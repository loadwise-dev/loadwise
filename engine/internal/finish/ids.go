package finish

import (
	"crypto/sha1"
	"encoding/hex"
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const findingIDLength = 12

// HashParts is finding-id-hash hashParts: the short hash behind a stable finding id.
func HashParts(parts ...string) string {
	sum := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:findingIDLength]
}

// lineReader is finding-ids createLineReader: the trimmed text of a file's line, "" for an unreadable file or a line
// past its end. Lines split on \n and \r\n.
type lineReader struct {
	env   *Env
	files map[string][]string
	// hashes keeps each line's id: a one-line file can hold thousands of findings, and hashing the line for each of
	// them is quadratic.
	hashes map[lineKey]string
}

type lineKey struct {
	ruleID, relative, absolute string
	index                      int
}

func (r *lineReader) hash(ruleID, relative, absolute string, index int) string {
	key := lineKey{ruleID: ruleID, relative: relative, absolute: absolute, index: index}
	if known, ok := r.hashes[key]; ok {
		return known
	}
	hashed := HashParts(ruleID, relative, r.text(absolute, index))
	r.hashes[key] = hashed
	return hashed
}

func newLineReader(env *Env, files map[string][]string) *lineReader {
	if files == nil {
		files = map[string][]string{}
	}
	return &lineReader{env: env, files: files, hashes: map[lineKey]string{}}
}

func (r *lineReader) text(absolute string, index int) string {
	lines, ok := r.files[absolute]
	if !ok {
		if text, readable := r.env.Sources.Read(absolute); readable {
			lines = SplitLines(text)
		}
		r.files[absolute] = lines
	}
	if index < 0 || index >= len(lines) {
		return ""
	}
	return jskit.Trim(lines[index])
}

// SplitLines is text.split(/\r?\n/).
func SplitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for index, line := range lines[:len(lines)-1] {
		lines[index] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// lineIndex is `line - 1` as an array index: false when line is not a whole number.
func lineIndex(line float64) (int, bool) {
	if line != math.Trunc(line) || math.IsInf(line, 0) || math.IsNaN(line) {
		return 0, false
	}
	return int(line) - 1, true
}

// numberOr is `value ?? fallback` for a numeric field; a non-number other than null and undefined becomes NaN, which
// indexes nothing.
func numberOr(value jsv.Value, fallback float64) float64 {
	switch typed := value.(type) {
	case nil:
		return fallback
	case float64:
		return typed
	case int:
		return float64(typed)
	}
	if jsv.IsUndefined(value) {
		return fallback
	}
	return math.NaN()
}

// JSString is String(value) for the values findings hold.
func JSString(value jsv.Value) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return jskit.NumberToString(typed)
	case int:
		return jskit.NumberToString(float64(typed))
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil && !jsv.IsUndefined(item) {
				parts[index] = JSString(item)
			}
		}
		return strings.Join(parts, ",")
	case *jsv.Object:
		return "[object Object]"
	}
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return ""
}

func (e *Env) sourceBaseID(finding *jsv.Object, root string, lines *lineReader) string {
	ruleID := JSString(finding.Get("ruleId"))
	file, isString := finding.Get("file").(string)
	if !isString {
		target := finding.Get("target")
		if target == nil || jsv.IsUndefined(target) {
			target = ""
		}
		return HashParts(ruleID, JSString(target))
	}
	absolute := e.Resolve(file)
	relative := e.RelativePosix(root, absolute)
	index, ok := lineIndex(numberOr(finding.Get("line"), 0))
	if !ok {
		return HashParts(ruleID, relative, "")
	}
	return lines.hash(ruleID, relative, absolute, index)
}

// AssignSourceIDs is performance/cli/finding-ids assignFindingIds: every finding gets its stable id. Finding files are
// relative to the working directory.
func (e *Env) AssignSourceIDs(findings []*jsv.Object, root string) {
	lines := newLineReader(e, nil)
	bases := make([]string, len(findings))
	for index, finding := range findings {
		base := e.sourceBaseID(finding, root, lines)
		if key := finding.Get("fixSelectionKey"); !jsv.IsUndefined(key) {
			base = HashParts(base, JSString(key))
		}
		bases[index] = base
	}
	e.disambiguateFindingIDs(findings, bases, func(finding *jsv.Object) (string, bool) {
		file, ok := finding.Get("file").(string)
		if !ok {
			return "", false
		}
		return e.Resolve(file), true
	})
}

// AssignMaintIDs is maintainability/cli/finding-ids assignFindingIds. Finding files are relative to root; sourceLines
// holds lines the scan already split, by absolute path, and receives the ones read here.
func (e *Env) AssignMaintIDs(findings []*jsv.Object, root string, sourceLines map[string][]string) {
	lines := newLineReader(e, sourceLines)
	bases := make([]string, len(findings))
	// The findings are in file order.
	previous, absolute, relative := "", e.Resolve(root, ""), ""
	relative = e.RelativePosix(root, absolute)
	for index, finding := range findings {
		file := ""
		if value := finding.Get("file"); !jsv.Nullish(value) {
			file = JSString(value)
		}
		if file != previous {
			previous, absolute = file, e.Resolve(root, file)
			relative = e.RelativePosix(root, absolute)
		}
		ruleID := JSString(finding.Get("ruleId"))
		if line, ok := lineIndex(numberOr(finding.Get("line"), 0)); ok {
			bases[index] = lines.hash(ruleID, relative, absolute, line)
		} else {
			bases[index] = HashParts(ruleID, relative, "")
		}
	}
	e.disambiguateFindingIDs(findings, bases, func(finding *jsv.Object) (string, bool) {
		value := finding.Get("file")
		if jsv.Nullish(value) {
			return "", false
		}
		return e.Resolve(root, JSString(value)), true
	})
}

// FindingBaseIDs is findingBaseIds: the ids without declaration names or collision suffixes, which baselines record.
// normalizedLine, when set, gives a line's text in place of the file's.
func (e *Env) FindingBaseIDs(findings []*jsv.Object, root string, normalizedLine func(file string, line jsv.Value) (string, bool)) []string {
	raw := newLineReader(e, nil)
	// The same minified line can supply many findings. A baseline fingerprints
	// that line once per rule, whether it reads normalized tokens or raw text.
	type baselineLocation struct {
		ruleID, file string
		line         float64
	}
	fingerprints := map[baselineLocation]string{}
	ids := make([]string, len(findings))
	for index, finding := range findings {
		ruleID := JSString(finding.Get("ruleId"))
		file, isString := finding.Get("file").(string)
		if !isString {
			target := finding.Get("target")
			if target == nil || jsv.IsUndefined(target) {
				target = ""
			}
			ids[index] = HashParts(ruleID, JSString(target))
			continue
		}
		line := finding.Get("line")
		lineNumber, numeric := line.(float64)
		location := baselineLocation{ruleID, file, lineNumber}
		if known, ok := fingerprints[location]; numeric && ok {
			ids[index] = known
			continue
		}
		absolute := e.Resolve(file)
		relative := e.RelativePosix(root, absolute)
		text, ok := "", false
		if normalizedLine != nil {
			text, ok = normalizedLine(file, line)
		}
		if !ok {
			if position, valid := lineIndex(numberOr(line, 0)); valid {
				text = raw.text(absolute, position)
			}
		}
		ids[index] = HashParts(ruleID, relative, text)
		if numeric {
			fingerprints[location] = ids[index]
		}
	}
	return ids
}

// disambiguateFindingIDs is disambiguateFindingIds. Identical findings on identical lines share a base hash; when the
// copies sit in differently named declarations, each id also hashes its declaration names. Copies the names cannot
// tell apart get -2, -3 and so on, in output order.
func (e *Env) disambiguateFindingIDs(findings []*jsv.Object, bases []string, absoluteFileOf func(*jsv.Object) (string, bool)) {
	copies := map[string][]int{}
	var order []string
	for index, base := range bases {
		if _, seen := copies[base]; !seen {
			order = append(order, base)
		}
		copies[base] = append(copies[base], index)
	}
	requested := map[string]map[float64]bool{}
	var requestedOrder []string
	filesByIndex := map[int]string{}
	for _, base := range order {
		indexes := copies[base]
		if len(indexes) < 2 {
			continue
		}
		for _, index := range indexes {
			line := findings[index].Get("line")
			file, ok := absoluteFileOf(findings[index])
			if !ok || jsv.IsUndefined(line) {
				continue
			}
			filesByIndex[index] = file
			if requested[file] == nil {
				requested[file] = map[float64]bool{}
				requestedOrder = append(requestedOrder, file)
			}
			if number, isNumber := line.(float64); isNumber {
				requested[file][number] = true
			}
		}
	}
	declarationPath := e.declarationPathReader(requested, requestedOrder)
	keys := append([]string(nil), bases...)
	for _, base := range order {
		indexes := copies[base]
		if len(indexes) < 2 {
			continue
		}
		paths := make([][]string, len(indexes))
		distinct := map[string]bool{}
		for copyIndex, index := range indexes {
			if file, ok := filesByIndex[index]; ok {
				paths[copyIndex] = declarationPath(file, findings[index].Get("line"))
			}
			distinct[strings.Join(paths[copyIndex], "\x00")] = true
		}
		if len(distinct) < 2 {
			continue
		}
		for copyIndex, index := range indexes {
			keys[index] = HashParts(append([]string{base}, paths[copyIndex]...)...)
		}
	}
	seen := map[string]int{}
	for index, finding := range findings {
		seen[keys[index]]++
		if count := seen[keys[index]]; count == 1 {
			finding.Set("id", keys[index])
		} else {
			finding.Set("id", keys[index]+"-"+jskit.NumberToString(float64(count)))
		}
	}
}

var scriptFile = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)

// declarationPathReader is createDeclarationPathReader: the names of the declarations that enclose each requested
// line, outermost first.
func (e *Env) declarationPathReader(requested map[string]map[float64]bool, order []string) func(string, jsv.Value) []string {
	paths := map[string]map[float64][]string{}
	for _, absolute := range order {
		isComponent := sharedmisc.IsComponentFile(absolute)
		if !isComponent && !scriptFile.MatchString(absolute) {
			continue
		}
		text, ok := e.Sources.Read(absolute)
		if !ok {
			continue
		}
		var source *ast.SourceFile
		if isComponent {
			script, err := sharedmisc.ExtractComponentScript(absolute, text)
			if err != nil || script == nil {
				continue
			}
			source = parseLatest(absolute+script.Extension, script.Text)
		} else if source = e.Sources.Tree(absolute); source == nil || source.Text() != text {
			source = parseLatest(absolute, text)
		}
		paths[absolute] = indexDeclarationPaths(source, requested[absolute])
	}
	return func(absolute string, line jsv.Value) []string {
		number, ok := line.(float64)
		if !ok {
			return nil
		}
		return paths[absolute][number]
	}
}

// parseLatest is ts.createSourceFile(name, text, ScriptTarget.Latest, false): the kind comes from the name.
func parseLatest(name string, text string) *ast.SourceFile {
	normalized := tspath.NormalizePath(name)
	options := ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(strings.ToLower(normalized)))
}

func declarationName(node *ast.Node, source *ast.SourceFile) (string, bool) {
	switch node.Kind {
	case ast.KindFunctionDeclaration, ast.KindFunctionExpression, ast.KindClassDeclaration, ast.KindClassExpression:
		if name := node.Name(); name != nil && name.Kind == ast.KindIdentifier {
			return name.Text(), name.Text() != ""
		}
		return "", false
	case ast.KindConstructor:
		return "constructor", true
	case ast.KindMethodDeclaration, ast.KindGetAccessor, ast.KindSetAccessor, ast.KindPropertyDeclaration,
		ast.KindPropertyAssignment, ast.KindVariableDeclaration:
		name := node.Name()
		if name == nil {
			return "", false
		}
		text := source.Text()[scanner.GetTokenPosOfNode(name, source, false):name.End()]
		return text, text != ""
	}
	return "", false
}

type declarationRequest struct {
	line     float64
	position int
}

// IndexDeclarationPaths walks source once in source order, returning the enclosing declaration
// names for each requested 1-based line.
func IndexDeclarationPaths(source *ast.SourceFile, lines map[float64]bool) map[float64][]string {
	return indexDeclarationPaths(source, lines)
}

// indexDeclarationPaths walks the tree once in source order, consuming each requested line's first non-blank position
// in the first child that contains it.
func indexDeclarationPaths(source *ast.SourceFile, lines map[float64]bool) map[float64][]string {
	lineStarts := source.ECMALineMap()
	text := source.Text()
	var requests []declarationRequest
	for line := range lines {
		if line != math.Trunc(line) || line < 1 || line > float64(len(lineStarts)) {
			continue
		}
		position := int(lineStarts[int(line)-1])
		for position < len(text) && (text[position] == ' ' || text[position] == '\t') {
			position++
		}
		requests = append(requests, declarationRequest{line: line, position: position})
	}
	jskit.SortStable(requests, func(left, right declarationRequest) int {
		switch {
		case left.line < right.line:
			return -1
		case left.line > right.line:
			return 1
		}
		return 0
	})
	paths := map[float64][]string{}
	next := 0
	recordBefore := func(end int, names []string) {
		for next < len(requests) && requests[next].position < end {
			paths[requests[next].line] = names
			next++
		}
	}
	var visit func(node *ast.Node, names []string)
	visit = func(node *ast.Node, names []string) {
		node.ForEachChild(func(child *ast.Node) bool {
			if tsx.IsReparsed(child) {
				return false
			}
			if next == len(requests) || requests[next].position >= node.End() {
				return true
			}
			if requests[next].position >= child.End() {
				return false
			}
			start := scanner.GetTokenPosOfNode(child, source, false)
			if start >= child.End() {
				return false
			}
			recordBefore(start, names)
			if next == len(requests) || requests[next].position >= child.End() {
				return false
			}
			if name, ok := declarationName(child, source); ok {
				visit(child, append(append([]string(nil), names...), name))
			} else {
				visit(child, names)
			}
			return false
		})
		recordBefore(node.End(), names)
	}
	visit(source.AsNode(), nil)
	return paths
}
