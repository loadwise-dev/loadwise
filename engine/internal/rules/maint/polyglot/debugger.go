package polyglot

import (
	"path/filepath"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var pythonDebuggerExempt = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|testing|scripts?|tools?|debug|dev|examples|fixtures)/|_test\.py$|(?:^|/)(?:test_[^/]*|__main__|conftest|debug|(?:[^/]*_)?i?pdb)\.py$`)

// hasLocalPdb reports whether a pdb module beside the file or in a package ancestor can shadow the standard one.
// Different launch styles put either the script directory or a package ancestor on sys.path.
func hasLocalPdb(root string, file string) bool {
	project, err := filepath.Abs(root)
	if err != nil {
		return true
	}
	directory := filepath.Dir(filepath.Join(project, filepath.FromSlash(file)))
	for {
		relative, err := filepath.Rel(project, directory)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) ||
			filepath.IsAbs(relative) {
			return true
		}
		for _, name := range []string{"pdb.py", "pdb.pyc", "pdb/__init__.py", "pdb/__init__.pyc"} {
			if _, err := observed.Stat(filepath.Join(directory, filepath.FromSlash(name))); err == nil {
				return true
			}
		}
		if relative == "." {
			return false
		}
		directory = filepath.Dir(directory)
	}
}

func (s *scan) addPythonDebuggerFindings(file string, matches []*match) {
	if pythonDebuggerExempt.MatchString(file) {
		return
	}
	var calls, imports, guards []*match
	wildcardImportEnd := -1
	for _, parsed := range matches {
		switch parsed.RuleID {
		case "python-debugger-call":
			calls = append(calls, parsed)
		case "python-debugger-import":
			imports = append(imports, parsed)
		case "python-debugger-script-guard":
			guards = append(guards, parsed)
		case "python-debugger-wildcard-import":
			wildcardImportEnd = max(wildcardImportEnd, parsed.Range.ByteOffset.End)
		}
	}
	if len(calls) == 0 {
		return
	}
	hasStdlibImport := len(imports) > 0 && !hasLocalPdb(s.request.Root, file)
	possibleShadows := map[string]bool{}
	parameterScopes := map[string][]*match{}
	for _, parsed := range matches {
		// Parameters shadow within the function body and nested closures, not sibling functions or defaults.
		if name, scoped := strings.CutPrefix(parsed.RuleID, "python-debugger-parameter-"); scoped {
			parameterScopes[name] = append(parameterScopes[name], parsed)
			continue
		}
		if parsed.RuleID != "python-debugger-binding" {
			continue
		}
		if parsed.Text != "breakpoint" && containsMatch(imports, func(candidate *match) bool {
			return candidate.Range.ByteOffset.Start <= parsed.Range.ByteOffset.Start &&
				candidate.Range.ByteOffset.End >= parsed.Range.ByteOffset.End
		}) {
			continue
		}
		possibleShadows[parsed.Text] = true
	}
	var lines []string
	for _, call := range calls {
		name := call.Text
		offset := call.Range.ByteOffset.Start
		if possibleShadows[name] || containsMatch(parameterScopes[name], func(body *match) bool {
			return body.Range.ByteOffset.Start <= offset && body.Range.ByteOffset.End >= call.Range.ByteOffset.End
		}) {
			continue
		}
		if name != "breakpoint" {
			if !hasStdlibImport || !containsMatch(imports, func(candidate *match) bool {
				return candidate.Text == name && candidate.Range.ByteOffset.End < offset &&
					candidate.Range.ByteOffset.Start > wildcardImportEnd
			}) {
				continue
			}
		} else if wildcardImportEnd != -1 {
			continue
		}
		if containsMatch(guards, func(guard *match) bool {
			return guard.Range.ByteOffset.Start <= offset && guard.Range.ByteOffset.End >= call.Range.ByteOffset.End
		}) {
			continue
		}
		if lines == nil {
			source, _ := observed.ReadFile(filepath.Join(s.request.Root, filepath.FromSlash(file)))
			lines = strings.Split(string(source), "\n")
		}
		if isDebuggerSwitchedOn(lines, call.Range.Start.Line) {
			continue
		}
		s.findings = append(s.findings, finding{File: file, Line: call.Range.Start.Line + 1,
			Column: call.Range.Start.Column + 1, RuleID: "python-interactive-debugger",
			Message: "This Python call enters an interactive debugger and can pause production work."})
	}
}

var debuggerSwitch = regexp.MustCompile(`(?i)^(?:el)?if\s+(?:[\w.]+\.)?_*(?:is_|use_|enable_)?(?:interactive|debug|pdb|debugger|breakpoint)\w*\s*:`)

// isDebuggerSwitchedOn is whether a call is in the block of a condition that asks for the debugger by name, such as
// `if interactive:`. Blocks are read from the indentation above the call.
func isDebuggerSwitchedOn(lines []string, call int) bool {
	if call >= len(lines) {
		return false
	}
	if debuggerSwitch.MatchString(strings.TrimSpace(lines[call])) {
		return true
	}
	depth := pythonIndentation(lines[call])
	for index := call - 1; index >= 0 && depth > 0; index-- {
		code := strings.TrimSpace(lines[index])
		width := pythonIndentation(lines[index])
		if code == "" || strings.HasPrefix(code, "#") || width >= depth {
			continue
		}
		if debuggerSwitch.MatchString(code) {
			return true
		}
		depth = width
	}
	return false
}

func pythonIndentation(line string) int {
	const tabWidth = 8
	column := 0
	for _, character := range line {
		switch character {
		case ' ':
			column++
		case '\t':
			column += tabWidth - column%tabWidth
		default:
			return column
		}
	}
	return column
}

func containsMatch(matches []*match, test func(*match) bool) bool {
	for _, parsed := range matches {
		if test(parsed) {
			return true
		}
	}
	return false
}
