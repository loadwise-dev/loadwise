package sharedcore

import (
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// Helpers for the parts of Node's `path` module this unit uses. The engine keeps every path with forward slashes, so
// these work on `/` paths (also `C:/...`) and return `/` paths, where Node on Windows would return backslashes. A
// relative input stays relative: the engine's callers pass absolute paths, and the working directory is not known here.

func slashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

func isDriveLetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// rootLength includes the server and share for a UNC path.
func rootLength(file string) int {
	if strings.HasPrefix(file, "//") {
		return len(nodepath.Win32.Root(file))
	}
	if strings.HasPrefix(file, "/") {
		return 1
	}
	if len(file) >= 3 && file[1] == ':' && file[2] == '/' && isDriveLetter(file[0]) {
		return 3
	}
	return 0
}

// nodeIsAbsolute is path.isAbsolute.
func nodeIsAbsolute(file string) bool {
	return rootLength(slashes(file)) > 0
}

// nodeNormalize is path.normalize.
func nodeNormalize(file string) string {
	file = slashes(file)
	if file == "" {
		return "."
	}
	root := rootLength(file)
	rest := file[root:]
	trailing := strings.HasSuffix(rest, "/")
	parts := []string{}
	for part := range strings.SplitSeq(rest, "/") {
		switch {
		case part == "" || part == ".":
		case part == "..":
			if len(parts) > 0 && parts[len(parts)-1] != ".." {
				parts = parts[:len(parts)-1]
			} else if root == 0 {
				parts = append(parts, part)
			}
		default:
			parts = append(parts, part)
		}
	}
	result := file[:root] + strings.Join(parts, "/")
	if result == "" {
		result = "."
	}
	if trailing && len(parts) > 0 {
		result += "/"
	}
	return result
}

// nodeJoin is path.join.
func nodeJoin(segments ...string) string {
	nonEmpty := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment != "" {
			nonEmpty = append(nonEmpty, segment)
		}
	}
	if len(nonEmpty) == 0 {
		return "."
	}
	// Joining a single slash and a child must not manufacture a UNC root.
	if len(nonEmpty) > 1 {
		nonEmpty[0] = strings.TrimSuffix(nonEmpty[0], "/")
	}
	return nodeNormalize(strings.Join(nonEmpty, "/"))
}

// withoutTrailingSlashes drops the trailing separators of a path, keeping its root.
func withoutTrailingSlashes(file string) string {
	root := rootLength(file)
	for len(file) > root && strings.HasSuffix(file, "/") {
		file = file[:len(file)-1]
	}
	return file
}

// nodeResolve is path.resolve for absolute inputs: the last absolute segment starts the path.
func nodeResolve(segments ...string) string {
	resolved := ""
	for index := len(segments) - 1; index >= 0; index-- {
		segment := slashes(segments[index])
		if segment == "" {
			continue
		}
		if resolved == "" {
			resolved = segment
		} else {
			resolved = strings.TrimSuffix(segment, "/") + "/" + resolved
		}
		if rootLength(segment) > 0 {
			break
		}
	}
	if resolved == "" {
		return "."
	}
	return withoutTrailingSlashes(nodeNormalize(resolved))
}

// nodeDirname is path.dirname.
func nodeDirname(file string) string {
	file = withoutTrailingSlashes(slashes(file))
	root := rootLength(file)
	if len(file) == root && root > 0 {
		return file
	}
	index := strings.LastIndex(file, "/")
	switch {
	case index < 0:
		return "."
	case index < root:
		return file[:root]
	}
	return withoutTrailingSlashes(file[:index])
}

// nodeBasename is path.basename.
func nodeBasename(file string) string {
	file = withoutTrailingSlashes(slashes(file))
	return file[strings.LastIndex(file, "/")+1:]
}

// nodeParseRoot is path.parse(file).root.
func nodeParseRoot(file string) string {
	file = slashes(file)
	return file[:rootLength(file)]
}

func foldPathCase(text string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(text)
	}
	return text
}

// nodeRelative is path.relative: comparison ignores case on Windows, as Node's does there.
func nodeRelative(from string, to string) string {
	resolvedFrom, resolvedTo := nodeResolve(from), nodeResolve(to)
	if foldPathCase(resolvedFrom) == foldPathCase(resolvedTo) {
		return ""
	}
	fromRoot, toRoot := nodeParseRoot(resolvedFrom), nodeParseRoot(resolvedTo)
	if foldPathCase(fromRoot) != foldPathCase(toRoot) {
		return resolvedTo
	}
	fromParts := splitSegments(resolvedFrom[len(fromRoot):])
	toParts := splitSegments(resolvedTo[len(toRoot):])
	common := 0
	for common < len(fromParts) && common < len(toParts) && foldPathCase(fromParts[common]) == foldPathCase(toParts[common]) {
		common++
	}
	parts := make([]string, 0, len(fromParts)-common+len(toParts)-common)
	for range fromParts[common:] {
		parts = append(parts, "..")
	}
	parts = append(parts, toParts[common:]...)
	return strings.Join(parts, "/")
}

func splitSegments(file string) []string {
	if file == "" {
		return nil
	}
	return strings.Split(file, "/")
}
