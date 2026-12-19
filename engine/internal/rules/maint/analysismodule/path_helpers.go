package analysismodule

import "strings"

// Node's `path` module as the engine needs it. The engine keeps every path with forward slashes, so the platform
// functions (platformJoin, platformResolve, ...) take and return `/` paths where Node on Windows would return
// backslashes, and understand a drive root such as `C:/`. The posix functions are `path.posix` exactly, so `C:/x` is
// an ordinary relative path to them. Ported from Node's lib/path.js. A relative input to platformResolve stays relative:
// the callers pass absolute roots.

// normalizeSegments is normalizeString of Node's lib/path.js for `/` separators.
func normalizeSegments(text string, allowAboveRoot bool) string {
	result := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var code byte
	for index := 0; index <= len(text); index++ {
		if index < len(text) {
			code = text[index]
		} else if code == '/' {
			break
		} else {
			code = '/'
		}
		if code == '/' {
			if lastSlash == index-1 || dots == 1 {
				// NOOP
			} else if dots == 2 {
				if len(result) < 2 || lastSegmentLength != 2 || result[len(result)-1] != '.' || result[len(result)-2] != '.' {
					if len(result) > 2 {
						lastSlashIndex := strings.LastIndex(result, "/")
						if lastSlashIndex == -1 {
							result = ""
							lastSegmentLength = 0
						} else {
							result = result[:lastSlashIndex]
							lastSegmentLength = len(result) - 1 - strings.LastIndex(result, "/")
						}
						lastSlash = index
						dots = 0
						continue
					} else if len(result) != 0 {
						result = ""
						lastSegmentLength = 0
						lastSlash = index
						dots = 0
						continue
					}
				}
				if allowAboveRoot {
					if len(result) > 0 {
						result += "/.."
					} else {
						result = ".."
					}
					lastSegmentLength = 2
				}
			} else {
				if len(result) > 0 {
					result += "/" + text[lastSlash+1:index]
				} else {
					result = text[lastSlash+1 : index]
				}
				lastSegmentLength = index - lastSlash - 1
			}
			lastSlash = index
			dots = 0
		} else if code == '.' && dots != -1 {
			dots++
		} else {
			dots = -1
		}
	}
	return result
}

// posixNormalize is path.posix.normalize.
func posixNormalize(text string) string {
	if len(text) == 0 {
		return "."
	}
	isAbsolute := text[0] == '/'
	trailingSeparator := text[len(text)-1] == '/'
	text = normalizeSegments(text, !isAbsolute)
	if len(text) == 0 {
		if isAbsolute {
			return "/"
		}
		if trailingSeparator {
			return "./"
		}
		return "."
	}
	if trailingSeparator {
		text += "/"
	}
	if isAbsolute {
		return "/" + text
	}
	return text
}

// posixJoin is path.posix.join.
func posixJoin(parts ...string) string {
	joined := ""
	hasJoined := false
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		if !hasJoined {
			joined = part
			hasJoined = true
		} else {
			joined += "/" + part
		}
	}
	if !hasJoined {
		return "."
	}
	return posixNormalize(joined)
}

// posixIsAbsolute is path.posix.isAbsolute.
func posixIsAbsolute(text string) bool {
	return len(text) > 0 && text[0] == '/'
}

// posixDirname is path.posix.dirname.
func posixDirname(text string) string {
	if len(text) == 0 {
		return "."
	}
	hasRoot := text[0] == '/'
	end := -1
	matchedSlash := true
	for index := len(text) - 1; index >= 1; index-- {
		if text[index] == '/' {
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
	return text[:end]
}

// posixBasename is path.posix.basename(text).
func posixBasename(text string) string {
	end := len(text)
	for end > 0 && text[end-1] == '/' {
		end--
	}
	if end == 0 {
		return ""
	}
	start := strings.LastIndex(text[:end], "/") + 1
	return text[start:end]
}

// posixExtname is path.posix.extname.
func posixExtname(text string) string {
	startDot := -1
	startPart := 0
	end := -1
	matchedSlash := true
	preDotState := 0
	for index := len(text) - 1; index >= 0; index-- {
		code := text[index]
		if code == '/' {
			if !matchedSlash {
				startPart = index + 1
				break
			}
			continue
		}
		if end == -1 {
			matchedSlash = false
			end = index + 1
		}
		if code == '.' {
			if startDot == -1 {
				startDot = index
			} else if preDotState != 1 {
				preDotState = 1
			}
		} else if startDot != -1 {
			preDotState = -1
		}
	}
	if startDot == -1 || end == -1 || preDotState == 0 ||
		(preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return text[startDot:end]
}

// rootOf splits a `/` path into its root (`/`, `C:/` or "") and the rest.
func rootOf(text string) (string, string) {
	if strings.HasPrefix(text, "/") {
		return "/", text[1:]
	}
	if len(text) >= 3 && text[1] == ':' && text[2] == '/' &&
		((text[0] >= 'a' && text[0] <= 'z') || (text[0] >= 'A' && text[0] <= 'Z')) {
		return text[:3], text[3:]
	}
	return "", text
}

func withForwardSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// platformIsAbsolute is path.isAbsolute.
func platformIsAbsolute(text string) bool {
	root, _ := rootOf(withForwardSlashes(text))
	return root != ""
}

// platformNormalize is path.normalize.
func platformNormalize(text string) string {
	text = withForwardSlashes(text)
	if text == "" {
		return "."
	}
	root, rest := rootOf(text)
	trailing := strings.HasSuffix(rest, "/")
	normalized := normalizeSegments(rest, root == "")
	if normalized == "" && root == "" {
		if trailing {
			return "./"
		}
		return "."
	}
	if trailing && normalized != "" {
		normalized += "/"
	}
	return root + normalized
}

// platformJoin is path.join.
func platformJoin(parts ...string) string {
	joined := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if joined == "" {
			joined = part
		} else {
			joined += "/" + part
		}
	}
	if joined == "" {
		return "."
	}
	return platformNormalize(joined)
}

// platformResolve is path.resolve for the arguments the callers pass: the right-most absolute argument starts the
// path, and a path with no absolute argument stays relative.
func platformResolve(parts ...string) string {
	resolved := ""
	for index := len(parts) - 1; index >= 0; index-- {
		part := withForwardSlashes(parts[index])
		if part == "" {
			continue
		}
		if resolved == "" {
			resolved = part
		} else {
			resolved = part + "/" + resolved
		}
		if platformIsAbsolute(part) {
			break
		}
	}
	if resolved == "" {
		return "."
	}
	normalized := platformNormalize(resolved)
	root, _ := rootOf(normalized)
	if len(normalized) > len(root) && strings.HasSuffix(normalized, "/") {
		normalized = normalized[:len(normalized)-1]
	}
	return normalized
}

// platformDirname is path.dirname.
func platformDirname(text string) string {
	text = withForwardSlashes(text)
	root, rest := rootOf(text)
	if rest == "" {
		if root == "" {
			return "."
		}
		return root
	}
	parent := posixDirname(rest)
	if parent == "." {
		if root == "" {
			return "."
		}
		return strings.TrimSuffix(root, "/") + "/"
	}
	return root + strings.TrimPrefix(parent, "/")
}

// platformBasename is path.basename(text).
func platformBasename(text string) string {
	return posixBasename(withForwardSlashes(text))
}

// platformRelative is path.relative.
func platformRelative(from string, to string) string {
	from = platformResolve(from)
	to = platformResolve(to)
	if from == to {
		return ""
	}
	fromRoot, fromRest := rootOf(from)
	toRoot, toRest := rootOf(to)
	if !strings.EqualFold(fromRoot, toRoot) {
		return to
	}
	fromParts := splitSegments(fromRest)
	toParts := splitSegments(toRest)
	shared := 0
	for shared < len(fromParts) && shared < len(toParts) && fromParts[shared] == toParts[shared] {
		shared++
	}
	segments := []string{}
	for range fromParts[shared:] {
		segments = append(segments, "..")
	}
	segments = append(segments, toParts[shared:]...)
	return strings.Join(segments, "/")
}

func splitSegments(text string) []string {
	segments := []string{}
	for _, segment := range strings.Split(text, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	return segments
}

// posixResolve is path.posix.resolve for callers that pass an absolute argument: the right-most absolute argument
// starts the path.
func posixResolve(parts ...string) string {
	resolved := ""
	absolute := false
	for index := len(parts) - 1; index >= 0 && !absolute; index-- {
		if parts[index] == "" {
			continue
		}
		if resolved == "" {
			resolved = parts[index]
		} else {
			resolved = parts[index] + "/" + resolved
		}
		absolute = posixIsAbsolute(parts[index])
	}
	resolved = normalizeSegments(resolved, !absolute)
	if absolute {
		return "/" + resolved
	}
	if resolved == "" {
		return "."
	}
	return resolved
}
