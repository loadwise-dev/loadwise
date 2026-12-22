package nodepath

import (
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// nodePath is Node's `path` module for one platform (path.win32 or path.posix), on strings only: relative paths are
// resolved against cwd instead of process.cwd(), and nothing touches the file system.
type nodePath struct {
	windows bool
	cwd     string
}

func (p nodePath) sep() string {
	if p.windows {
		return `\`
	}
	return "/"
}

func (p nodePath) isSeparator(character byte) bool {
	return character == '/' || p.windows && character == '\\'
}

func isDeviceRoot(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// popSegment removes the last segment for a ".."; false when there is none to remove, the result being empty or
// ending in ".." itself.
func popSegment(result string, lastSegmentLength int, separator string) (string, int, bool) {
	if len(result) >= 2 && lastSegmentLength == 2 && result[len(result)-1] == '.' && result[len(result)-2] == '.' {
		return result, lastSegmentLength, false
	}
	if len(result) > 2 {
		lastSlashIndex := strings.LastIndex(result, separator)
		if lastSlashIndex == -1 {
			return "", 0, true
		}
		result = result[:lastSlashIndex]
		return result, len(result) - 1 - strings.LastIndex(result, separator), true
	}
	if len(result) != 0 {
		return "", 0, true
	}
	return result, lastSegmentLength, false
}

func appendParent(result, separator string) string {
	if len(result) > 0 {
		return result + separator + ".."
	}
	return ".."
}

// normalizeString resolves "." and ".." segments; it is Node's normalizeString. Separators are ASCII, so byte
// indices give the same cuts as Node's UTF-16 ones.
func normalizeString(path string, allowAboveRoot bool, separator string, isSeparator func(byte) bool) string {
	result := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var character byte
	for index := 0; index <= len(path); index++ {
		if index < len(path) {
			character = path[index]
		} else if isSeparator(character) {
			break
		} else {
			character = '/'
		}
		if isSeparator(character) {
			switch {
			case lastSlash == index-1 || dots == 1:
			case dots == 2:
				if popped, length, ok := popSegment(result, lastSegmentLength, separator); ok {
					result, lastSegmentLength = popped, length
				} else if allowAboveRoot {
					result, lastSegmentLength = appendParent(result, separator), 2
				}
			default:
				if len(result) > 0 {
					result += separator + path[lastSlash+1:index]
				} else {
					result = path[lastSlash+1 : index]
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
	return result
}

// uncRoot reads the `\\server\share` prefix of a Windows path that starts with two separators. It returns the server
// part, the index after the share name, and whether a share name was found.
func (p nodePath) uncRoot(path string) (server string, end int, shareStart int, ok bool) {
	j := 2
	last := j
	for j < len(path) && !p.isSeparator(path[j]) {
		j++
	}
	if j >= len(path) || j == last {
		return "", 0, 0, false
	}
	server = path[last:j]
	last = j
	for j < len(path) && p.isSeparator(path[j]) {
		j++
	}
	if j >= len(path) || j == last {
		return "", 0, 0, false
	}
	last = j
	for j < len(path) && !p.isSeparator(path[j]) {
		j++
	}
	return server, j, last, true
}

func (p nodePath) isAbsolute(path string) bool {
	if !p.windows {
		return strings.HasPrefix(path, "/")
	}
	if path == "" {
		return false
	}
	return p.isSeparator(path[0]) || len(path) > 2 && isDeviceRoot(path[0]) && path[1] == ':' && p.isSeparator(path[2])
}

// splitRoot is the Windows device of a non-empty path, where the rest of it starts and whether it is absolute.
func (p nodePath) splitRoot(path string) (device string, rootEnd int, absolute bool) {
	if len(path) == 1 {
		if p.isSeparator(path[0]) {
			return "", 1, true
		}
		return "", 0, false
	}
	if p.isSeparator(path[0]) {
		if !p.isSeparator(path[1]) {
			return "", 1, true
		}
		server, end, shareStart, ok := p.uncRoot(path)
		if !ok {
			return "", 0, true
		}
		if server != "." && server != "?" {
			return `\\` + server + `\` + path[shareStart:end], end, true
		}
		return `\\` + server, 4, true
	}
	if !isDeviceRoot(path[0]) || path[1] != ':' {
		return "", 0, false
	}
	if len(path) > 2 && p.isSeparator(path[2]) {
		return path[:2], 3, true
	}
	return path[:2], 2, false
}

// resolve is path.resolve(...paths).
func (p nodePath) resolve(paths ...string) string {
	if !p.windows {
		return p.resolvePosix(paths)
	}
	resolvedDevice := ""
	resolvedTail := ""
	resolvedAbsolute := false
	for index := len(paths) - 1; index >= -1; index-- {
		var path string
		switch {
		case index >= 0:
			path = paths[index]
			if path == "" {
				continue
			}
		case resolvedDevice == "":
			path = p.cwd
			if len(paths) == 0 || len(paths) == 1 && (paths[0] == "" || paths[0] == ".") && path != "" && p.isSeparator(path[0]) {
				return path
			}
		default:
			// Node reads the drive's own working directory from the environment; the scan only knows one.
			path = p.cwd
			if jskit.ToLowerCase(jskit.Slice(path, 0, 2)) != jskit.ToLowerCase(resolvedDevice) && len(path) > 2 && path[2] == '\\' {
				path = resolvedDevice + `\`
			}
		}
		device, rootEnd, absolute := p.splitRoot(path)
		if device != "" {
			if resolvedDevice == "" {
				resolvedDevice = device
			} else if jskit.ToLowerCase(device) != jskit.ToLowerCase(resolvedDevice) {
				continue
			}
		}
		if resolvedAbsolute {
			if resolvedDevice != "" {
				break
			}
		} else {
			resolvedTail = path[rootEnd:] + `\` + resolvedTail
			resolvedAbsolute = absolute
			if absolute && resolvedDevice != "" {
				break
			}
		}
	}
	resolvedTail = normalizeString(resolvedTail, !resolvedAbsolute, `\`, p.isSeparator)
	if resolvedAbsolute {
		return resolvedDevice + `\` + resolvedTail
	}
	if resolved := resolvedDevice + resolvedTail; resolved != "" {
		return resolved
	}
	return "."
}

func (p nodePath) resolvePosix(paths []string) string {
	if (len(paths) == 0 || len(paths) == 1 && (paths[0] == "" || paths[0] == ".")) && strings.HasPrefix(p.cwd, "/") {
		return p.cwd
	}
	resolvedPath := ""
	resolvedAbsolute := false
	for index := len(paths) - 1; index >= -1 && !resolvedAbsolute; index-- {
		path := p.cwd
		if index >= 0 {
			path = paths[index]
		}
		if path == "" {
			continue
		}
		resolvedPath = path + "/" + resolvedPath
		resolvedAbsolute = path[0] == '/'
	}
	resolvedPath = normalizeString(resolvedPath, !resolvedAbsolute, "/", p.isSeparator)
	if resolvedAbsolute {
		return "/" + resolvedPath
	}
	if resolvedPath != "" {
		return resolvedPath
	}
	return "."
}

// namespaceDevice is the device of a \\.\ or \\?\ path and where the rest of it starts.
func namespaceDevice(path, server string) (string, int) {
	colon := strings.IndexByte(path, ':')
	if colon+1 >= 4 {
		if possible := path[4 : colon+1]; isWindowsReservedName(possible, len(possible)-1) {
			return `\\?\` + possible, 4 + len(possible)
		}
	}
	return `\\` + server, 4
}

// normalize is path.normalize.
func (p nodePath) normalize(path string) string {
	if path == "" {
		return "."
	}
	if !p.windows {
		absolute := path[0] == '/'
		trailing := path[len(path)-1] == '/'
		path = normalizeString(path, !absolute, "/", p.isSeparator)
		if path == "" {
			if absolute {
				return "/"
			}
			if trailing {
				return "./"
			}
			return "."
		}
		if trailing {
			path += "/"
		}
		if absolute {
			return "/" + path
		}
		return path
	}
	rootEnd := 0
	device := ""
	hasDevice := false
	absolute := false
	if len(path) == 1 {
		if path[0] == '/' {
			return `\`
		}
		return path
	}
	if p.isSeparator(path[0]) {
		absolute = true
		if p.isSeparator(path[1]) {
			if server, end, shareStart, ok := p.uncRoot(path); ok {
				switch {
				case server == "." || server == "?":
					device, rootEnd = namespaceDevice(path, server)
					hasDevice = true
				case end == len(path):
					return `\\` + server + `\` + path[shareStart:] + `\`
				default:
					device = `\\` + server + `\` + path[shareStart:end]
					hasDevice = true
					rootEnd = end
				}
			}
		} else {
			rootEnd = 1
		}
	} else if colon := strings.IndexByte(path, ':'); colon > 0 {
		if isDeviceRoot(path[0]) && colon == 1 {
			device = path[:2]
			hasDevice = true
			rootEnd = 2
			if len(path) > 2 && p.isSeparator(path[2]) {
				absolute = true
				rootEnd = 3
			}
		} else if isWindowsReservedName(path, colon) {
			device = path[:colon+1]
			hasDevice = true
			rootEnd = colon + 1
		}
	}
	tail := ""
	if rootEnd < len(path) {
		tail = normalizeString(path[rootEnd:], !absolute, `\`, p.isSeparator)
	}
	if tail == "" && !absolute {
		tail = "."
	}
	if tail != "" && p.isSeparator(path[len(path)-1]) {
		tail += `\`
	}
	if !absolute && !hasDevice && strings.Contains(path, ":") {
		// CVE-2024-36139: a relative tail must not read as a drive or device path.
		if len(tail) >= 2 && isDeviceRoot(tail[0]) && tail[1] == ':' {
			return `.\` + tail
		}
		for index := strings.IndexByte(path, ':'); index != -1; {
			if index == len(path)-1 || p.isSeparator(path[index+1]) {
				return `.\` + tail
			}
			next := strings.IndexByte(path[index+1:], ':')
			if next == -1 {
				break
			}
			index += 1 + next
		}
	}
	if isWindowsReservedName(path, strings.IndexByte(path, ':')) {
		return `.\` + device + tail
	}
	if !hasDevice {
		if absolute {
			return `\` + tail
		}
		return tail
	}
	if absolute {
		return device + `\` + tail
	}
	return device + tail
}

// leadingSeparators counts the separators that start the first part of a Windows join, and whether the joined path's
// leading ones collapse to one: they stay for a UNC path.
func (p nodePath) leadingSeparators(first string) (count int, collapse bool) {
	if !p.isSeparator(first[0]) {
		return 0, true
	}
	if len(first) <= 1 || !p.isSeparator(first[1]) {
		return 1, true
	}
	if len(first) <= 2 {
		return 2, true
	}
	if p.isSeparator(first[2]) {
		return 3, true
	}
	return 2, false
}

// join is path.join.
func (p nodePath) join(paths ...string) string {
	joined := ""
	first := ""
	found := false
	for _, path := range paths {
		if path == "" {
			continue
		}
		if !found {
			joined, first, found = path, path, true
		} else {
			joined += p.sep() + path
		}
	}
	if !found {
		return "."
	}
	if p.windows {
		slashCount, needsReplace := p.leadingSeparators(first)
		if needsReplace {
			for slashCount < len(joined) && p.isSeparator(joined[slashCount]) {
				slashCount++
			}
			if slashCount >= 2 {
				joined = `\` + joined[slashCount:]
			}
		}
		// A part naming a reserved device skips normalization.
		for _, part := range strings.Split(joined, `\`) {
			if colon := strings.IndexByte(part, ':'); part != "" && colon != -1 && isWindowsReservedName(part, colon) {
				return strings.ReplaceAll(joined, "/", `\`)
			}
		}
	}
	return p.normalize(joined)
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"COM\u00b9": true, "COM\u00b2": true, "COM\u00b3": true,
	"LPT\u00b9": true, "LPT\u00b2": true, "LPT\u00b3": true,
}

// isWindowsReservedName is Node's check of path.slice(0, colonIndex) against the reserved device names; a colonIndex
// of -1 slices to the last character, as in JavaScript.
func isWindowsReservedName(path string, colonIndex int) bool {
	var device string
	if colonIndex < 0 {
		device = jskit.Slice(path, 0, jskit.Length(path)+colonIndex)
	} else {
		device = path[:colonIndex]
	}
	return windowsReservedNames[jskit.ToUpperCase(device)]
}

// parentSeparator is where the last segment of the path is cut off, looking back no further than lowest and past
// trailing separators; -1 when nowhere.
func (p nodePath) parentSeparator(path string, lowest int) int {
	matchedSlash := true
	for index := len(path) - 1; index >= lowest; index-- {
		if !p.isSeparator(path[index]) {
			matchedSlash = false
		} else if !matchedSlash {
			return index
		}
	}
	return -1
}

// separatorRootEnd is where the root of a Windows path of two bytes or more that starts with a separator ends.
func (p nodePath) separatorRootEnd(path string) int {
	if !p.isSeparator(path[1]) {
		return 1
	}
	_, end, shareStart, ok := p.uncRoot(path)
	switch {
	case !ok:
		return 1
	case end == len(path):
		return end
	case end != shareStart:
		return end + 1
	}
	return 1
}

// dirname is path.dirname.
func (p nodePath) dirname(path string) string {
	if path == "" {
		return "."
	}
	if !p.windows {
		hasRoot := path[0] == '/'
		end := p.parentSeparator(path, 1)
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
	if len(path) == 1 {
		if p.isSeparator(path[0]) {
			return path
		}
		return "."
	}
	rootEnd := -1
	offset := 0
	if p.isSeparator(path[0]) {
		rootEnd = p.separatorRootEnd(path)
		offset = rootEnd
	} else if isDeviceRoot(path[0]) && path[1] == ':' {
		rootEnd = 2
		if len(path) > 2 && p.isSeparator(path[2]) {
			rootEnd = 3
		}
		offset = rootEnd
	}
	end := p.parentSeparator(path, offset)
	if end == -1 {
		if rootEnd == -1 {
			return "."
		}
		end = rootEnd
	}
	return path[:end]
}

// basename is path.basename without an extension.
func (p nodePath) basename(path string) string {
	start := 0
	end := -1
	matchedSlash := true
	if p.windows && len(path) >= 2 && isDeviceRoot(path[0]) && path[1] == ':' {
		start = 2
	}
	for index := len(path) - 1; index >= start; index-- {
		if p.isSeparator(path[index]) {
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

// root is path.parse(path).root.
func (p nodePath) root(path string) string {
	if path == "" {
		return ""
	}
	if !p.windows {
		if path[0] == '/' {
			return "/"
		}
		return ""
	}
	if len(path) == 1 {
		if p.isSeparator(path[0]) {
			return path
		}
		return ""
	}
	rootEnd := 0
	if p.isSeparator(path[0]) {
		rootEnd = p.separatorRootEnd(path)
	} else if isDeviceRoot(path[0]) && path[1] == ':' {
		if len(path) <= 2 {
			return path
		}
		rootEnd = 2
		if p.isSeparator(path[2]) {
			if len(path) == 3 {
				return path
			}
			rootEnd = 3
		}
	}
	return path[:rootEnd]
}

// relative is path.relative(from, to).
func (p nodePath) relative(from, to string) string {
	if from == to {
		return ""
	}
	if !p.windows {
		return p.relativePosix(from, to)
	}
	fromOriginal := utf16.Encode([]rune(p.resolve(from)))
	toOriginal := utf16.Encode([]rune(p.resolve(to)))
	if equalUnits(fromOriginal, toOriginal) {
		return ""
	}
	fromUnits := lowerUnits(fromOriginal)
	toUnits := lowerUnits(toOriginal)
	if equalUnits(fromUnits, toUnits) {
		return ""
	}
	if len(fromOriginal) != len(fromUnits) || len(toOriginal) != len(toUnits) {
		return relativeBySegments(unitsString(fromOriginal), unitsString(toOriginal))
	}
	const backslash = '\\'
	fromStart := 0
	for fromStart < len(fromUnits) && fromUnits[fromStart] == backslash {
		fromStart++
	}
	fromEnd := len(fromUnits)
	for fromEnd-1 > fromStart && fromUnits[fromEnd-1] == backslash {
		fromEnd--
	}
	fromLength := fromEnd - fromStart
	toStart := 0
	for toStart < len(toUnits) && toUnits[toStart] == backslash {
		toStart++
	}
	toEnd := len(toUnits)
	for toEnd-1 > toStart && toUnits[toEnd-1] == backslash {
		toEnd--
	}
	toLength := toEnd - toStart
	length := min(fromLength, toLength)
	lastCommonSep := -1
	index := 0
	for ; index < length; index++ {
		fromCode := fromUnits[fromStart+index]
		if fromCode != toUnits[toStart+index] {
			break
		} else if fromCode == backslash {
			lastCommonSep = index
		}
	}
	if index != length {
		if lastCommonSep == -1 {
			return unitsString(toOriginal)
		}
	} else {
		if toLength > length {
			if toUnits[toStart+index] == backslash {
				return unitsString(toOriginal[toStart+index+1:])
			}
			if index == 2 {
				return unitsString(toOriginal[toStart+index:])
			}
		}
		if fromLength > length {
			if fromUnits[fromStart+index] == backslash {
				lastCommonSep = index
			} else if index == 2 {
				lastCommonSep = 3
			}
		}
		if lastCommonSep == -1 {
			lastCommonSep = 0
		}
	}
	out := ""
	for index = fromStart + lastCommonSep + 1; index <= fromEnd; index++ {
		if index == fromEnd || fromUnits[index] == backslash {
			if out == "" {
				out = ".."
			} else {
				out += `\..`
			}
		}
	}
	toStart += lastCommonSep
	if out != "" {
		return out + unitsString(toOriginal[toStart:toEnd])
	}
	if toOriginal[toStart] == backslash {
		toStart++
	}
	return unitsString(toOriginal[toStart:toEnd])
}

// relativeBySegments is Node's win32 relative for paths whose lowercase form changes length.
func relativeBySegments(from, to string) string {
	fromSplit := strings.Split(from, `\`)
	toSplit := strings.Split(to, `\`)
	if fromSplit[len(fromSplit)-1] == "" {
		fromSplit = fromSplit[:len(fromSplit)-1]
	}
	if toSplit[len(toSplit)-1] == "" {
		toSplit = toSplit[:len(toSplit)-1]
	}
	length := min(len(fromSplit), len(toSplit))
	index := 0
	for ; index < length; index++ {
		if jskit.ToLowerCase(fromSplit[index]) != jskit.ToLowerCase(toSplit[index]) {
			break
		}
	}
	switch {
	case index == 0:
		return to
	case index == length:
		if len(toSplit) > length {
			return strings.Join(toSplit[index:], `\`)
		}
		if len(fromSplit) > length {
			return strings.Repeat(`..\`, len(fromSplit)-1-index) + ".."
		}
		return ""
	}
	return strings.Repeat(`..\`, len(fromSplit)-index) + strings.Join(toSplit[index:], `\`)
}

func (p nodePath) relativePosix(from, to string) string {
	from = p.resolve(from)
	to = p.resolve(to)
	if from == to {
		return ""
	}
	const fromStart = 1
	fromEnd := len(from)
	fromLength := fromEnd - fromStart
	const toStart = 1
	toLength := len(to) - toStart
	length := min(fromLength, toLength)
	lastCommonSep := -1
	index := 0
	for ; index < length; index++ {
		fromCode := from[fromStart+index]
		if fromCode != to[toStart+index] {
			break
		} else if fromCode == '/' {
			lastCommonSep = index
		}
	}
	if index == length {
		if toLength > length {
			if to[toStart+index] == '/' {
				return to[toStart+index+1:]
			}
			if index == 0 {
				return to[toStart+index:]
			}
		} else if fromLength > length {
			if from[fromStart+index] == '/' {
				lastCommonSep = index
			} else if index == 0 {
				lastCommonSep = 0
			}
		}
	}
	out := ""
	for index = fromStart + lastCommonSep + 1; index <= fromEnd; index++ {
		if index == fromEnd || from[index] == '/' {
			if out == "" {
				out = ".."
			} else {
				out += "/.."
			}
		}
	}
	return out + to[toStart+lastCommonSep:]
}

func equalUnits(left, right []uint16) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func lowerUnits(units []uint16) []uint16 {
	return utf16.Encode([]rune(jskit.ToLowerCase(unitsString(units))))
}

func unitsString(units []uint16) string {
	return string(utf16.Decode(units))
}
