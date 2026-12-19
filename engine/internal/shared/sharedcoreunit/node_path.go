package sharedcoreunit

import (
	"os"
	"strings"
)

// Helpers for the parts of Node's `path` module this unit uses, as sharedcore keeps them (they are unexported there).
// The engine keeps every path with forward slashes, so these work on `/` paths (also `C:/...`) and return `/` paths,
// where Node on Windows would return backslashes.
// TODO(H-shared-core): replace with exported helpers when sharedcore offers them.

func slashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

func isDriveLetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// rootLength is the length of the root of an absolute path: `/` is 1, `C:/` is 3, a relative path 0.
func rootLength(file string) int {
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
	for _, part := range strings.Split(rest, "/") {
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

// withoutTrailingSlashes drops the trailing separators of a path, keeping its root.
func withoutTrailingSlashes(file string) string {
	root := rootLength(file)
	for len(file) > root && strings.HasSuffix(file, "/") {
		file = file[:len(file)-1]
	}
	return file
}

// nodeResolve is path.resolve: the last absolute segment starts the path, and a path that stays relative continues
// from the working directory.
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
			resolved = segment + "/" + resolved
		}
		if rootLength(segment) > 0 {
			break
		}
	}
	if rootLength(resolved) == 0 {
		workingDirectory, err := os.Getwd()
		if err == nil {
			resolved = slashes(workingDirectory) + "/" + resolved
		}
	}
	if resolved == "" {
		return "."
	}
	return withoutTrailingSlashes(nodeNormalize(resolved))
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
	return nodeNormalize(strings.Join(nonEmpty, "/"))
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

// nodeExtname is path.extname.
func nodeExtname(file string) string {
	base := file[strings.LastIndex(slashes(file), "/")+1:]
	dot := strings.LastIndex(base, ".")
	if dot <= 0 || base == ".." {
		return ""
	}
	return base[dot:]
}
