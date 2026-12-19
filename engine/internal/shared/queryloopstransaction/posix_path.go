// The parts of Node's `path.posix` that transaction-context-routing.ts calls. They have no TypeScript file of their
// own; Go's `path` package differs (it drops a trailing slash and cleans differently), so the Node algorithms are
// ported as they are.
package queryloopstransaction

import "strings"

// posixDirname is path.posix.dirname.
func posixDirname(path string) string {
	if len(path) == 0 {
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

// posixExtname is path.posix.extname.
func posixExtname(path string) string {
	startDot := -1
	startPart := 0
	end := -1
	matchedSlash := true
	// The state of the characters before the first dot found from the end: 0 none, 1 dot seen, -1 other characters
	// came before it.
	preDotState := 0
	for index := len(path) - 1; index >= 0; index-- {
		character := path[index]
		if character == '/' {
			// A path separator ends the last path component unless only trailing separators were seen.
			if !matchedSlash {
				startPart = index + 1
				break
			}
			continue
		}
		if end == -1 {
			// The end of the extension is the end of the last path component.
			matchedSlash = false
			end = index + 1
		}
		if character == '.' {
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
	return path[startDot:end]
}

// posixNormalizeString is normalizeString of Node's path module for the posix separator.
func posixNormalizeString(path string, allowAboveRoot bool) string {
	var result strings.Builder
	current := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var character byte
	for index := 0; index <= len(path); index++ {
		if index < len(path) {
			character = path[index]
		} else if character == '/' {
			break
		} else {
			character = '/'
		}
		if character == '/' {
			if lastSlash == index-1 || dots == 1 {
				// NOOP
			} else if dots == 2 {
				if len(current) < 2 || lastSegmentLength != 2 || current[len(current)-1] != '.' || current[len(current)-2] != '.' {
					if len(current) > 2 {
						lastSlashIndex := strings.LastIndex(current, "/")
						if lastSlashIndex == -1 {
							current = ""
							lastSegmentLength = 0
						} else {
							current = current[:lastSlashIndex]
							lastSegmentLength = len(current) - 1 - strings.LastIndex(current, "/")
						}
						lastSlash = index
						dots = 0
						continue
					} else if len(current) != 0 {
						current = ""
						lastSegmentLength = 0
						lastSlash = index
						dots = 0
						continue
					}
				}
				if allowAboveRoot {
					if len(current) > 0 {
						current += "/.."
					} else {
						current = ".."
					}
					lastSegmentLength = 2
				}
			} else {
				if len(current) > 0 {
					current += "/" + path[lastSlash+1:index]
				} else {
					current = path[lastSlash+1 : index]
				}
				lastSegmentLength = index - lastSlash - 1
			}
			lastSlash = index
			dots = 0
		} else if character == '.' && dots != -1 {
			dots++
		} else {
			dots = -1
		}
	}
	result.WriteString(current)
	return result.String()
}

// posixNormalize is path.posix.normalize.
func posixNormalize(path string) string {
	if len(path) == 0 {
		return "."
	}
	isAbsolute := path[0] == '/'
	trailingSeparator := path[len(path)-1] == '/'
	normalized := posixNormalizeString(path, !isAbsolute)
	if len(normalized) == 0 {
		if isAbsolute {
			return "/"
		}
		if trailingSeparator {
			return "./"
		}
		return "."
	}
	if trailingSeparator {
		normalized += "/"
	}
	if isAbsolute {
		return "/" + normalized
	}
	return normalized
}

// posixJoin is path.posix.join for two arguments.
func posixJoin(first string, second string) string {
	joined := ""
	for _, argument := range []string{first, second} {
		if len(argument) == 0 {
			continue
		}
		if joined == "" {
			joined = argument
		} else {
			joined += "/" + argument
		}
	}
	if joined == "" {
		return "."
	}
	return posixNormalize(joined)
}
