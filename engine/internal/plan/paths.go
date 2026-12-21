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
