package plan

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// resolveNative is path.resolve of an absolute name: native separators, `.` and `..` resolved.
func resolveNative(file string) string {
	return filepath.Clean(filepath.FromSlash(file))
}

// canonicalFileName is TypeScript's getCanonicalFileName on this platform.
func canonicalFileName(file string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return jskit.ToLowerCase(file)
	}
	return file
}

// fileKey is lib/shared/system/file-key.ts.
func fileKey(file string) string {
	resolved := resolveNative(file)
	if runtime.GOOS == "windows" {
		return jskit.ToLowerCase(resolved)
	}
	return resolved
}

// relativePosix is path.relative with `/` separators.
func relativePosix(from, to string) string {
	relative, err := filepath.Rel(from, to)
	if err != nil {
		return filepath.ToSlash(to)
	}
	if relative == "." {
		return ""
	}
	return filepath.ToSlash(relative)
}

// nodeExtname is path.extname.
func nodeExtname(file string) string {
	base := file[strings.LastIndexAny(file, `/\`)+1:]
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || strings.Trim(base, ".") == "" {
		return ""
	}
	return base[dot:]
}

var (
	declarationFile   = regexp.MustCompile(`(?i)\.d\.[cm]?ts$`)
	analyzableSource  = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	generatedConfig   = regexp.MustCompile(`(?:^|[\\/])\.(?:nuxt|svelte-kit|astro|nitro|next|output|react-router)[\\/]`)
	lineBreaks        = regexp.MustCompile("[\r\n\u0085\u2028\u2029]")
	componentFileName = regexp.MustCompile(`(?i)\.(?:vue|svelte)$`)
)

// isSourceInput is isSourceInput of source-inputs.ts, and isAnalyzableSource of maintainability/scan.ts.
func isSourceInput(file string) bool {
	return analyzableSource.MatchString(file) && !declarationFile.MatchString(file)
}

// terminalSafe is lib/shared/system/terminal-safe.ts: control characters other than a newline, a tab and a
// line-ending carriage return, and bidi controls, become U+FFFD.
func terminalSafe(text string) string {
	runes := []rune(text)
	var builder strings.Builder
	for index, character := range runes {
		switch {
		case character == '\r':
			if index+1 == len(runes) || runes[index+1] == '\n' {
				builder.WriteRune(character)
			} else {
				builder.WriteRune('\uFFFD')
			}
		case character == '\n' || character == '\t':
			builder.WriteRune(character)
		case character < 0x20 || (character >= 0x7f && character <= 0x9f) || isBidiControl(character):
			builder.WriteRune('\uFFFD')
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

func isBidiControl(character rune) bool {
	return character == 0x061C || character == 0x200E || character == 0x200F ||
		(character >= 0x202A && character <= 0x202E) || (character >= 0x2066 && character <= 0x2069)
}

// escapeLineBreaks is the replacement config-root-files.ts makes so a note stays on one line.
func escapeLineBreaks(text string) string {
	return lineBreaks.ReplaceAllStringFunc(text, func(lineBreak string) string {
		switch lineBreak {
		case "\r":
			return `\r`
		case "\n":
			return `\n`
		}
		return fmt.Sprintf(`\u%04x`, []rune(lineBreak)[0])
	})
}
