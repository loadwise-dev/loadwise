// Package nodepath is Node's `path` module as pure string functions, for both flavors: Win32 (backslashes, drive
// letters, UNC and device roots, reserved device names, case-insensitive comparison) and Posix. Reports name files the
// way the JavaScript CLI did on the machine that ran it, so the finisher must reproduce node:path exactly rather than
// use path/filepath, whose cleaning, relative paths and roots differ. Nothing here touches the file system: the
// working directory is passed in.
package nodepath

import "strings"

// Flavor is one of Node's path implementations.
type Flavor struct {
	windows bool
}

var (
	// Win32 is path.win32.
	Win32 = Flavor{windows: true}
	// Posix is path.posix.
	Posix = Flavor{}
)

func (f Flavor) in(cwd string) nodePath { return nodePath{windows: f.windows, cwd: cwd} }

// Sep is path.sep.
func (f Flavor) Sep() string { return f.in("").sep() }

// IsWindows reports whether f is Win32.
func (f Flavor) IsWindows() bool { return f.windows }

// Resolve is path.resolve(segments...) with cwd as process.cwd().
func (f Flavor) Resolve(cwd string, segments ...string) string { return f.in(cwd).resolve(segments...) }

// Normalize is path.normalize(path).
func (f Flavor) Normalize(path string) string { return f.in("").normalize(path) }

// IsAbsolute is path.isAbsolute(path).
func (f Flavor) IsAbsolute(path string) bool { return f.in("").isAbsolute(path) }

// Join is path.join(segments...).
func (f Flavor) Join(segments ...string) string { return f.in("").join(segments...) }

// Relative is path.relative(from, to) with cwd as process.cwd().
func (f Flavor) Relative(cwd, from, to string) string { return f.in(cwd).relative(from, to) }

// RelativePosix is shared/system/posix-path relativePosix: path.relative with the platform separator turned into
// "/".
func (f Flavor) RelativePosix(cwd, from, to string) string {
	return f.ToPosix(f.Relative(cwd, from, to))
}

// ToPosix is toPosixPath: the platform separator replaced by "/" (a no-op on Posix).
func (f Flavor) ToPosix(path string) string {
	if !f.windows {
		return path
	}
	return strings.ReplaceAll(path, `\`, "/")
}

// Basename is path.basename(path).
func (f Flavor) Basename(path string) string { return f.in("").basename(path) }

// Dirname is path.dirname(path).
func (f Flavor) Dirname(path string) string { return f.in("").dirname(path) }

// Root is path.parse(path).root.
func (f Flavor) Root(path string) string { return f.in("").root(path) }

// Extname is path.extname(path).
func (f Flavor) Extname(path string) string {
	p := f.in("")
	start := 0
	if f.windows && len(path) >= 2 && isDeviceRoot(path[0]) && path[1] == ':' {
		start = 2
	}
	startDot := -1
	startPart := start
	end := -1
	matchedSlash := true
	preDotState := 0
	for index := len(path) - 1; index >= start; index-- {
		code := path[index]
		if p.isSeparator(code) {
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
	if startDot == -1 || end == -1 || preDotState == 0 || (preDotState == 1 && startDot == end-1 && startDot == startPart+1) {
		return ""
	}
	return path[startDot:end]
}

// NormalizeSegments is node:path's normalizeString for "/": it resolves "." and ".." segments and collapses
// separators, without reading a leading or trailing one.
func NormalizeSegments(path string, allowAboveRoot bool) string {
	return normalizeString(path, allowAboveRoot, "/", Posix.in("").isSeparator)
}
