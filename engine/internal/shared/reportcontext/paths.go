package reportcontext

import (
	pathpkg "path"
	"strings"
	"unicode"
)

// javaScriptSpace is the character class of JavaScript's `\s`. Go's `\s` covers ASCII only, so every ported regular
// expression spells the class out.
const javaScriptSpace = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// isJavaScriptSpace reports whether the character is white space or a line terminator for String.prototype.trim.
func isJavaScriptSpace(character rune) bool {
	switch character {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return character >= 0x2000 && character <= 0x200a || unicode.Is(unicode.Zs, character)
}

// trimEnd is text.trimEnd().
func trimEnd(text string) string {
	return strings.TrimRightFunc(text, isJavaScriptSpace)
}

// normalizeSlashes is normalizeSlashes of lib/shared/system/posix-path.ts.
func normalizeSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// parentDirectory is path.dirname for a slash-separated absolute path; a root is its own parent.
func parentDirectory(directory string) string {
	index := strings.LastIndexByte(directory, '/')
	switch {
	case index < 0:
		return directory
	case index == 0:
		return "/"
	case strings.HasSuffix(directory[:index], ":"):
		return directory[:index+1]
	}
	return directory[:index]
}

// baseName is path.basename.
func baseName(file string) string {
	return file[strings.LastIndexByte(file, '/')+1:]
}

// joinPath is path.join(directory, name) for a plain entry name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// isAbsolutePath is path.isAbsolute for slash-separated paths, with a Windows drive letter or without.
func isAbsolutePath(file string) bool {
	if strings.HasPrefix(file, "/") {
		return true
	}
	return len(file) >= 3 && file[1] == ':' && file[2] == '/' && unicode.IsLetter(rune(file[0]))
}

// resolvePath is path.resolve(base, entry) for an absolute base.
func resolvePath(base string, entry string) string {
	entry = normalizeSlashes(entry)
	if isAbsolutePath(entry) {
		return pathpkg.Clean(entry)
	}
	return pathpkg.Clean(joinPath(base, entry))
}

// isOutsideRelative is `relative.startsWith('..') || path.isAbsolute(relative)`, the tests a relative path outside its
// base fails.
func isOutsideRelative(relative string) bool {
	return strings.HasPrefix(relative, "..") || isAbsolutePath(relative)
}
