// Go counterparts of the Node `path.posix` helpers the files of this unit import (a copy of the unexported helpers of
// shared/architecture, which no package exports).
package architecturequalitydata

import "strings"

// Node's `path.posix` and `path.win32.isAbsolute`, spelled out because Go's `path` package drops the trailing slash
// that `path.posix.normalize` and `join` keep. Ported from Node's lib/path.js.

func normalizePosixString(text string, allowAboveRoot bool) string {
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
	text = normalizePosixString(text, !isAbsolute)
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

// posixIsAbsolute is path.posix.isAbsolute.
func posixIsAbsolute(text string) bool {
	return len(text) > 0 && text[0] == '/'
}

// win32IsAbsolute is path.win32.isAbsolute.
func win32IsAbsolute(text string) bool {
	if len(text) == 0 {
		return false
	}
	if text[0] == '/' || text[0] == '\\' {
		return true
	}
	if len(text) > 2 && isWindowsDeviceRoot(text[0]) && text[1] == ':' && (text[2] == '/' || text[2] == '\\') {
		return true
	}
	return false
}

func isWindowsDeviceRoot(code byte) bool {
	return (code >= 'A' && code <= 'Z') || (code >= 'a' && code <= 'z')
}

// posixBasename is path.posix.basename(text).
func posixBasename(text string) string {
	end := len(text)
	for end > 0 && text[end-1] == '/' {
		end--
	}
	text = text[:end]
	return text[strings.LastIndex(text, "/")+1:]
}
