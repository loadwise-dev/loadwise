package template

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var styleProperties = jskit.NewSet("styles", "styleUrl", "styleUrls")

func hasContent(value *ast.Node) bool {
	expression := ast.SkipOuterExpressions(value, ast.OEKAll)
	if ast.IsStringLiteralLike(expression) {
		return len(jskit.Trim(expression.Text())) > 0
	}
	if ast.IsArrayLiteralExpression(expression) {
		for _, item := range expression.Elements() {
			if hasContent(item) {
				return true
			}
		}
		return false
	}
	return expression.Kind != ast.KindNullKeyword
}

// HasComponentStyles is hasComponentStyles; options is an object literal expression.
func HasComponentStyles(options *ast.Node) bool {
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			spreadExpression := ast.SkipOuterExpressions(property.Expression(), ast.OEKAll)
			// The TS `some` callback returns the result for this property only; the next property is still read.
			if !ast.IsObjectLiteralExpression(spreadExpression) || HasComponentStyles(spreadExpression) {
				return true
			}
			continue
		}
		name := property.Name()
		if name == nil || !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) || !styleProperties.Has(name.Text()) {
			continue
		}
		if !ast.IsPropertyAssignment(property) || hasContent(property.Initializer()) {
			return true
		}
	}
	return false
}

// CollectTemplateUrls reads the style metadata from the same component as templateUrl, even for a multi-component
// file.
func CollectTemplateUrls(file string, text string, styles *jskit.Map[string, bool]) {
	if !strings.Contains(text, "templateUrl") {
		return
	}
	scriptKind := core.GetScriptKindFromFileName(file)
	if scriptKind == core.ScriptKindUnknown {
		scriptKind = core.ScriptKindTS
	}
	// The caller may supply just the sibling name. Parsing requires an absolute path but never reads the disk.
	parserPath := tspath.GetNormalizedAbsolutePath(file, "/")
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: parserPath, Path: tspath.Path(parserPath)}, text, scriptKind)
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsObjectLiteralExpression(node) {
			for _, property := range node.Properties() {
				if !ast.IsPropertyAssignment(property) || !ast.IsStringLiteralLike(property.Initializer()) {
					continue
				}
				name := property.Name()
				if !(ast.IsIdentifier(name) || ast.IsStringLiteral(name)) || name.Text() != "templateUrl" {
					continue
				}
				template := win32Normalize(property.Initializer().Text())
				if win32Dirname(template) != "." {
					continue
				}
				known, _ := styles.Get(template)
				styles.Set(template, known || HasComponentStyles(node))
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
}

// isWin32PathSeparator is `isPathSeparator` of node:path's win32 implementation.
func isWin32PathSeparator(character byte) bool {
	return character == '/' || character == '\\'
}

func isWindowsDeviceRoot(character byte) bool {
	return (character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z')
}

// win32NormalizeString is normalizeString of node:path, called with the backslash separator.
func win32NormalizeString(path string, allowAboveRoot bool) string {
	result := ""
	lastSegmentLength := 0
	lastSlash := -1
	dots := 0
	var code byte
	for index := 0; index <= len(path); index++ {
		if index < len(path) {
			code = path[index]
		} else if isWin32PathSeparator(code) {
			break
		} else {
			code = '/'
		}
		if isWin32PathSeparator(code) {
			if lastSlash == index-1 || dots == 1 {
				// NOOP
			} else if dots == 2 {
				result, lastSegmentLength = win32ParentSegment(result, lastSegmentLength, allowAboveRoot)
			} else {
				result = win32AppendSegment(result, path[lastSlash+1:index])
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

// win32ParentSegment applies a `..` segment: it drops the last segment of result, or keeps the `..` where there is
// none to drop and the path may go above its root. It returns the new result and the length of its last segment.
func win32ParentSegment(result string, lastSegmentLength int, allowAboveRoot bool) (string, int) {
	if len(result) < 2 || lastSegmentLength != 2 || result[len(result)-1] != '.' || result[len(result)-2] != '.' {
		if len(result) > 2 {
			return win32DropLastSegment(result)
		} else if len(result) != 0 {
			return "", 0
		}
	}
	if !allowAboveRoot {
		return result, lastSegmentLength
	}
	return win32AppendSegment(result, ".."), 2
}

func win32DropLastSegment(result string) (string, int) {
	lastSlashIndex := strings.LastIndex(result, "\\")
	if lastSlashIndex == -1 {
		return "", 0
	}
	result = result[:lastSlashIndex]
	return result, len(result) - 1 - strings.LastIndex(result, "\\")
}

func win32AppendSegment(result string, segment string) string {
	if len(result) == 0 {
		return segment
	}
	return result + "\\" + segment
}

// win32UNCParts finds the server and the share of a path that starts with two separators; matched is false where it
// does not name both.
func win32UNCParts(path string) (server string, shareStart int, shareEnd int, matched bool) {
	length := len(path)
	j := 2
	last := j
	for j < length && !isWin32PathSeparator(path[j]) {
		j++
	}
	if j >= length || j == last {
		return "", 0, 0, false
	}
	server = path[last:j]
	last = j
	for j < length && isWin32PathSeparator(path[j]) {
		j++
	}
	if j >= length || j == last {
		return "", 0, 0, false
	}
	shareStart = j
	for j < length && !isWin32PathSeparator(path[j]) {
		j++
	}
	return server, shareStart, j, true
}

// win32Normalize is `path.win32.normalize`.
func win32Normalize(path string) string {
	length := len(path)
	if length == 0 {
		return "."
	}
	rootEnd := 0
	device := ""
	hasDevice := false
	isAbsolute := false
	code := path[0]
	if length == 1 {
		if code == '/' {
			return "\\"
		}
		return path
	}
	if isWin32PathSeparator(code) {
		// Possible UNC root
		isAbsolute = true
		if isWin32PathSeparator(path[1]) {
			server, shareStart, shareEnd, matched := win32UNCParts(path)
			if matched && shareEnd == length {
				// We matched a UNC root only
				return "\\\\" + server + "\\" + path[shareStart:] + "\\"
			}
			if matched {
				device = "\\\\" + server + "\\" + path[shareStart:shareEnd]
				hasDevice = true
				rootEnd = shareEnd
			}
		} else {
			rootEnd = 1
		}
	} else if isWindowsDeviceRoot(code) && path[1] == ':' {
		device = path[:2]
		hasDevice = true
		rootEnd = 2
		if length > 2 && isWin32PathSeparator(path[2]) {
			isAbsolute = true
			rootEnd = 3
		}
	}
	tail := ""
	if rootEnd < length {
		tail = win32NormalizeString(path[rootEnd:], !isAbsolute)
	}
	if len(tail) == 0 && !isAbsolute {
		tail = "."
	}
	if len(tail) > 0 && isWin32PathSeparator(path[length-1]) {
		tail += "\\"
	}
	if !isAbsolute && !hasDevice && strings.Contains(path, ":") {
		// Prevent a relative path from being taken for a drive-qualified one.
		if len(tail) >= 2 && isWindowsDeviceRoot(tail[0]) && tail[1] == ':' {
			return ".\\" + tail
		}
		index := strings.Index(path, ":")
		for index != -1 {
			if index == length-1 || isWin32PathSeparator(path[index+1]) {
				return ".\\" + tail
			}
			next := strings.Index(path[index+1:], ":")
			if next == -1 {
				break
			}
			index += 1 + next
		}
	}
	if !hasDevice {
		if isAbsolute {
			return "\\" + tail
		}
		return tail
	}
	if isAbsolute {
		return device + "\\" + tail
	}
	return device + tail
}

// win32Dirname is `path.win32.dirname`.
func win32Dirname(path string) string {
	length := len(path)
	if length == 0 {
		return "."
	}
	rootEnd := -1
	offset := 0
	code := path[0]
	if length == 1 {
		// `path` contains just a path separator, exit early to avoid unnecessary work or a dot.
		if isWin32PathSeparator(code) {
			return path
		}
		return "."
	}
	// Try to match a root
	if isWin32PathSeparator(code) {
		// Possible UNC root
		rootEnd = 1
		offset = 1
		if isWin32PathSeparator(path[1]) {
			_, _, shareEnd, matched := win32UNCParts(path)
			if matched && shareEnd == length {
				// We matched a UNC root only
				return path
			}
			if matched {
				// We matched a UNC root with leftovers
				rootEnd = shareEnd + 1
				offset = shareEnd + 1
			}
		}
	} else if isWindowsDeviceRoot(code) && path[1] == ':' {
		// Possible device root
		rootEnd = 2
		if length > 2 && isWin32PathSeparator(path[2]) {
			rootEnd = 3
		}
		offset = rootEnd
	}
	end := -1
	matchedSlash := true
	for index := length - 1; index >= offset; index-- {
		if isWin32PathSeparator(path[index]) {
			if !matchedSlash {
				end = index
				break
			}
		} else {
			// We saw the first non-path separator
			matchedSlash = false
		}
	}
	if end == -1 {
		if rootEnd == -1 {
			return "."
		}
		end = rootEnd
	}
	return path[:end]
}
