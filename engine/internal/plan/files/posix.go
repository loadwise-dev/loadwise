package files

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// posixJoin is path.posix.join(relative, name), which keeps a trailing slash where Go's path.Join drops it.
func posixJoin(relative, name string) string {
	if cleanSegments(name) {
		if relative == "." {
			return name
		}
		if cleanSegments(relative) {
			return strings.TrimSuffix(relative, "/") + "/" + name
		}
	}
	joined := relative
	if name != "" {
		if joined != "" {
			joined += "/"
		}
		joined += name
	}
	return nodepath.Posix.Normalize(joined)
}

// cleanSegments reports whether path.posix.normalize leaves a relative path unchanged.
func cleanSegments(path string) bool {
	if path == "" || path[0] == '/' {
		return false
	}
	start := 0
	for index := 0; index <= len(path); index++ {
		if index < len(path) && path[index] != '/' {
			continue
		}
		segment := path[start:index]
		if segment == "." || segment == ".." || (segment == "" && index != len(path)) {
			return false
		}
		start = index + 1
	}
	return true
}

// normalizeExclusion is path.posix.normalize(normalizeSlashes(value)).replace(/\/$/, "").
func normalizeExclusion(value string) string {
	return strings.TrimSuffix(nodepath.Posix.Normalize(strings.ReplaceAll(value, `\`, "/")), "/")
}

// generatedFile is generatedFile of lib/shared/system/project-files.ts, files a tool writes, which nobody edits:
// JavaScript's `i` without `u` folds ASCII letters only here.
func generatedFile(path string) bool {
	lower := asciiLower(path[max(0, len(path)-len("/.pnp.loader.mjs")):])
	if strings.HasSuffix(lower, ".map") {
		return true
	}
	for _, suffix := range []string{".min.js", ".min.cjs", ".min.mjs", ".min.css", ".dart.js"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	switch nodepath.Posix.Basename(lower) {
	case ".pnp.cjs", ".pnp.js", ".pnp.loader.mjs":
		return true
	}
	return false
}

func asciiLower(text string) string {
	bytes := []byte(text)
	for index, character := range bytes {
		if 'A' <= character && character <= 'Z' {
			bytes[index] = character + 'a' - 'A'
		}
	}
	return string(bytes)
}
