package edit

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// namedImport is `import { a, b } from 'module';` on one line: the text before the names, the names, and the rest.
type namedImport struct {
	head, namesText, tail, module string
	names                         []string
}

var (
	namedImportPattern = jsre.MustCompile(`^(\s*import\s+(?:type\s+)?\{)([^}]*)(\}\s*from\s*(['"])([^'"]+)\4.*)$`, "")
	importBinding      = jsre.MustCompile(`^(?:[a-zA-Z_$][\w$]*\s+as\s+)?([a-zA-Z_$][\w$]*)$`, "")
)

func parseNamedImport(line string) (namedImport, bool) {
	match := namedImportPattern.Exec(line)
	if match == nil {
		return namedImport{}, false
	}
	parsed := namedImport{head: match.Groups[1], namesText: match.Groups[2], tail: match.Groups[3], module: match.Groups[5]}
	for _, name := range strings.Split(parsed.namesText, ",") {
		if name = jskit.Trim(name); name != "" {
			parsed.names = append(parsed.names, name)
		}
	}
	return parsed, true
}

// distinctImportBindings compares local bindings, not imported names. Comments and modifiers need a full parser.
func distinctImportBindings(names []string) bool {
	seen := map[string]bool{}
	for _, name := range names {
		match := importBinding.Exec(name)
		if match == nil || seen[match.Groups[1]] {
			return false
		}
		seen[match.Groups[1]] = true
	}
	return true
}

func containsAll(names, wanted []string) bool {
	return !slices.ContainsFunc(wanted, func(name string) bool { return !slices.Contains(names, name) })
}

func namesMissingFrom(current, wanted []string) []string {
	return slices.DeleteFunc(slices.Clone(wanted), func(name string) bool { return slices.Contains(current, name) })
}

func (current namedImport) with(added []string) string {
	trimmed := jskit.TrimEnd(current.namesText)
	trailing := current.namesText[len(trimmed):]
	return current.head + strings.TrimSuffix(trimmed, ",") + ", " + strings.Join(added, ", ") + trailing + current.tail
}

// combineImportAdditions combines independently planned additions to the same unchanged one-line named import.
func combineImportAdditions(before, first, second string) (string, bool) {
	original, okOriginal := parseNamedImport(before)
	current, okCurrent := parseNamedImport(first)
	next, okNext := parseNamedImport(second)
	if !okOriginal || !okCurrent || !okNext || strings.ContainsAny(before+first+second, "\r\n") {
		return "", false
	}
	for _, proposed := range []namedImport{current, next} {
		if original.head != proposed.head || original.tail != proposed.tail || len(proposed.names) <= len(original.names) ||
			!slices.Equal(proposed.names[:len(original.names)], original.names) || !distinctImportBindings(proposed.names) {
			return "", false
		}
	}
	added := namesMissingFrom(current.names, next.names)
	if len(added) == 0 {
		return first, true
	}
	if !distinctImportBindings(slices.Concat(current.names, added)) {
		return "", false
	}
	return current.with(added), true
}

// mergedImport is where a stale import change goes: nowhere when every name is already imported.
type mergedImport struct {
	applied bool
	row     int
	line    string
}

// mergeNamedImport merges a one-line named-import change into that module's current import. Several fixes in one file
// often add names to the same line, and once one has, the line no longer matches the others' original text.
func mergeNamedImport(lines []string, change Change) (mergedImport, bool) {
	before, after := jskit.SplitLines(change.Before), jskit.SplitLines(change.After)
	if len(before) != 1 || len(after) != 1 {
		return mergedImport{}, false
	}
	original, okOriginal := parseNamedImport(before[0])
	wanted, okWanted := parseNamedImport(after[0])
	if !okOriginal || !okWanted || original.head != wanted.head || original.tail != wanted.tail {
		return mergedImport{}, false
	}
	// A stale import can absorb additions only. Merging a removal would silently keep the removed binding.
	unique := map[string]bool{}
	for _, name := range wanted.names {
		unique[name] = true
	}
	if len(unique) <= len(original.names) || !containsAll(wanted.names, original.names) {
		return mergedImport{}, false
	}
	row := locateRow(change.Line-1, len(lines)-1, false, func(row int) bool {
		candidate, ok := parseNamedImport(lines[row])
		return ok && candidate.module == wanted.module && jskit.Trim(candidate.head) == jskit.Trim(wanted.head) &&
			containsAll(candidate.names, original.names)
	})
	if row == -1 {
		return mergedImport{}, false
	}
	current, _ := parseNamedImport(lines[row])
	added := namesMissingFrom(current.names, wanted.names)
	switch {
	case len(added) == 0:
		return mergedImport{applied: true}, true
	case !distinctImportBindings(slices.Concat(current.names, added)):
		return mergedImport{}, false
	case len(current.names) == 0:
		return mergedImport{row: row, line: current.head + wanted.namesText + current.tail}, true
	}
	return mergedImport{row: row, line: current.with(added)}, true
}

func collectImportChange(lines []string, change Change, merged *jskit.Map[int, string]) error {
	target, ok := mergeNamedImport(lines, change)
	if !ok {
		return changedSinceScan(change)
	}
	if target.applied {
		return nil
	}
	line := target.line
	if previous, found := merged.Get(target.row); found {
		if line, ok = combineImportAdditions(lines[target.row], previous, target.line); !ok {
			return &Refused{Reason: overlappingChanges}
		}
	}
	merged.Set(target.row, line)
	return nil
}
