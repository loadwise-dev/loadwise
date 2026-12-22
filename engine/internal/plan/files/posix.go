package files

import "strings"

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
	return posixNormalize(joined)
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

// posixNormalize is path.posix.normalize.
func posixNormalize(path string) string {
	if path == "" {
		return "."
	}
	absolute := path[0] == '/'
	trailing := path[len(path)-1] == '/'
	normalized := normalizeString(path, !absolute)
	if normalized == "" {
		if absolute {
			return "/"
		}
		if trailing {
			return "./"
		}
		return "."
	}
	if trailing {
		normalized += "/"
	}
	if absolute {
		return "/" + normalized
	}
	return normalized
}

// normalizeString is Node's normalizeString for `/`: it resolves `.` and `..` segments and collapses separators.
func normalizeString(path string, allowAboveRoot bool) string {
	result := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var code byte
	for index := 0; index <= len(path); index++ {
		if index < len(path) {
			code = path[index]
		} else if code == '/' {
			break
		} else {
			code = '/'
		}
		if code != '/' {
			if code == '.' && dots != -1 {
				dots++
			} else {
				dots = -1
			}
			continue
		}
		switch {
		case lastSlash == index-1 || dots == 1:
		case dots == 2:
			if len(result) < 2 || lastSegmentLength != 2 || !strings.HasSuffix(result, "..") {
				if len(result) > 2 {
					if separator := strings.LastIndexByte(result, '/'); separator == -1 {
						result, lastSegmentLength = "", 0
					} else {
						result = result[:separator]
						lastSegmentLength = len(result) - 1 - strings.LastIndexByte(result, '/')
					}
					lastSlash, dots = index, 0
					continue
				} else if result != "" {
					result, lastSegmentLength = "", 0
					lastSlash, dots = index, 0
					continue
				}
			}
			if allowAboveRoot {
				if result != "" {
					result += "/.."
				} else {
					result = ".."
				}
				lastSegmentLength = 2
			}
		default:
			if result != "" {
				result += "/" + path[lastSlash+1:index]
			} else {
				result = path[lastSlash+1 : index]
			}
			lastSegmentLength = index - lastSlash - 1
		}
		lastSlash, dots = index, 0
	}
	return result
}

// posixDirname is path.posix.dirname: `sub/` has the parent `.`.
func posixDirname(path string) string {
	if path == "" {
		return "."
	}
	hasRoot := path[0] == '/'
	end := -1
	matchedSlash := true
	for index := len(path) - 1; index >= 1; index-- {
		if path[index] == '/' {
			if !matchedSlash {
				end = index
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if hasRoot {
			return "/"
		}
		return "."
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return path[:end]
}

// posixBasename is path.posix.basename without an extension: `sub/` is named `sub`.
func posixBasename(path string) string {
	start, end := 0, -1
	matchedSlash := true
	for index := len(path) - 1; index >= 0; index-- {
		if path[index] == '/' {
			if !matchedSlash {
				start = index + 1
				break
			}
		} else if end == -1 {
			matchedSlash = false
			end = index + 1
		}
	}
	if end == -1 {
		return ""
	}
	return path[start:end]
}

// normalizeExclusion is path.posix.normalize(normalizeSlashes(value)).replace(/\/$/, "").
func normalizeExclusion(value string) string {
	return strings.TrimSuffix(posixNormalize(strings.ReplaceAll(value, `\`, "/")), "/")
}

// generatedFile is generatedFile of lib/shared/system/project-files.ts, files a tool writes, which nobody edits:
// JavaScript's `i` without `u` folds ASCII letters only here.
func generatedFile(path string) bool {
	lower := asciiLower(path[max(0, len(path)-len("/.pnp.loader.mjs")):])
	if strings.HasSuffix(lower, ".map") {
		return true
	}
	for _, suffix := range []string{".min.js", ".min.cjs", ".min.mjs", ".min.css"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	switch posixBasename(lower) {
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
