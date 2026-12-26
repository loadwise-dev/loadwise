package files

import "strings"

// ignorePattern is one line of an exclude file, parsed as Git's dir.c parse_path_pattern does.
type ignorePattern struct {
	pattern       string
	noWildcardLen int
	negative      bool
	mustBeDir     bool
	noDir         bool
	endsWith      bool
}

// ignoreList is the patterns of one exclude file; base is its folder relative to the top with a trailing slash.
type ignoreList struct {
	base     string
	patterns []ignorePattern
}

// ignoreStack is the per-directory lists in effect for a folder, innermost first, over the repository-wide lists.
type ignoreStack struct {
	list   *ignoreList
	parent *ignoreStack
}

var utf8BOM = "\xef\xbb\xbf"

// parseIgnoreFile is add_patterns_from_buffer.
func parseIgnoreFile(text, base string) *ignoreList {
	text = strings.TrimPrefix(text, utf8BOM)
	list := &ignoreList{base: base}
	for len(text) > 0 {
		line, rest, found := strings.Cut(text, "\n")
		text = rest
		if !found && line == "" {
			break
		}
		if line == "" || line[0] == '#' {
			continue
		}
		line = strings.TrimSuffix(line, "\r")
		line = trimTrailingSpaces(line)
		list.patterns = append(list.patterns, parsePattern(line))
	}
	return list
}

// trimTrailingSpaces drops unescaped trailing spaces.
func trimTrailingSpaces(line string) string {
	lastSpace := -1
	for index := 0; index < len(line); index++ {
		switch line[index] {
		case ' ':
			if lastSpace < 0 {
				lastSpace = index
			}
		case '\\':
			index++
			if index >= len(line) {
				return line
			}
			lastSpace = -1
		default:
			lastSpace = -1
		}
	}
	if lastSpace >= 0 {
		return line[:lastSpace]
	}
	return line
}

func parsePattern(text string) ignorePattern {
	var pattern ignorePattern
	if strings.HasPrefix(text, "!") {
		pattern.negative = true
		text = text[1:]
	}
	length := len(text)
	if length > 0 && text[length-1] == '/' {
		length--
		pattern.mustBeDir = true
	}
	pattern.noDir = strings.IndexByte(text[:length], '/') < 0
	pattern.noWildcardLen = min(simpleLength(text), length)
	if strings.HasPrefix(text, "*") && simpleLength(text[1:]) == len(text)-1 {
		pattern.endsWith = true
	}
	pattern.pattern = text[:length]
	return pattern
}

func simpleLength(text string) int {
	for index := 0; index < len(text); index++ {
		if isGlobSpecial(text[index]) {
			return index
		}
	}
	return len(text)
}

// equalFold compares as fspathncmp: ASCII case folds when Git ignores case.
func equalFold(left, right string, ignoreCase bool) bool {
	if !ignoreCase {
		return left == right
	}
	if len(left) != len(right) {
		return false
	}
	for index := 0; index < len(left); index++ {
		if toLower(left[index]) != toLower(right[index]) {
			return false
		}
	}
	return true
}

func (pattern *ignorePattern) matchBasename(basename string, ignoreCase bool) bool {
	flags := wildFlags(0)
	if ignoreCase {
		flags = wildCasefold
	}
	switch {
	case pattern.noWildcardLen == len(pattern.pattern):
		return equalFold(pattern.pattern, basename, ignoreCase)
	case pattern.endsWith:
		suffix := pattern.pattern[1:]
		return len(suffix) <= len(basename) && equalFold(suffix, basename[len(basename)-len(suffix):], ignoreCase)
	}
	return wildmatch(pattern.pattern, basename, flags)
}

// matchPathname is match_pathname: the pattern is anchored at its file's folder.
func (pattern *ignorePattern) matchPathname(pathname, base string, ignoreCase bool) bool {
	text := pattern.pattern
	prefix := pattern.noWildcardLen
	if strings.HasPrefix(text, "/") {
		text = text[1:]
		prefix--
	}
	baseLength := max(len(base)-1, 0)
	if len(pathname) < baseLength+1 || (baseLength > 0 && pathname[baseLength] != '/') || !equalFold(pathname[:baseLength], base[:baseLength], ignoreCase) {
		return false
	}
	name := pathname
	if baseLength > 0 {
		name = pathname[baseLength+1:]
	}
	if prefix > 0 {
		if prefix > len(name) || !equalFold(text[:prefix], name[:prefix], ignoreCase) {
			return false
		}
		text, name = text[prefix:], name[prefix:]
		if text == "" && name == "" {
			return true
		}
	}
	flags := wildPathname
	if ignoreCase {
		flags |= wildCasefold
	}
	return wildmatch(text, name, flags)
}

// excluded is is_excluded for a path relative to the top: the innermost matching pattern decides.
func excluded(stack *ignoreStack, files []*ignoreList, pathname string, isDir, ignoreCase bool) bool {
	basename := pathname[strings.LastIndexByte(pathname, '/')+1:]
	check := func(list *ignoreList) (bool, bool) {
		for index := len(list.patterns) - 1; index >= 0; index-- {
			pattern := &list.patterns[index]
			if pattern.mustBeDir && !isDir {
				continue
			}
			var matched bool
			if pattern.noDir {
				matched = pattern.matchBasename(basename, ignoreCase)
			} else {
				matched = pattern.matchPathname(pathname, list.base, ignoreCase)
			}
			if matched {
				return !pattern.negative, true
			}
		}
		return false, false
	}
	for level := stack; level != nil; level = level.parent {
		if result, found := check(level.list); found {
			return result
		}
	}
	for index := len(files) - 1; index >= 0; index-- {
		if result, found := check(files[index]); found {
			return result
		}
	}
	return false
}
