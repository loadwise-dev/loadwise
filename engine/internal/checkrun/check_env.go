package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// lookupEnv tells an empty variable from an unset one when the check reads the process environment; a custom
// Options.Getenv treats "" as unset.
func (c *Context) lookupEnv(name string) (string, bool) {
	if c.Options.Getenv == nil {
		return os.LookupEnv(name)
	}
	value := c.Getenv(name)
	return value, value != ""
}

// asciiLower is what a JavaScript /i regular expression without the u flag folds: ASCII letters only.
func asciiLower(text string) string {
	return strings.Map(func(character rune) rune {
		if 'A' <= character && character <= 'Z' {
			return character + 'a' - 'A'
		}
		return character
	}, text)
}

// scanCacheSupported refuses a check whose checkers' cachedRun of scan-cache.ts would print: its diagnostics, or
// the note about an untrusted cache directory. Any doubt about the directory falls back. The Go check neither
// replays nor stores cache entries; a replay has the output of a fresh scan.
func (c *Context) scanCacheSupported() error {
	if c.Getenv("LOADWISE_SCAN_CACHE_DEBUG") == "1" {
		return unsupported("LOADWISE_SCAN_CACHE_DEBUG")
	}
	if c.Getenv("LOADWISE_NO_CACHE") == "1" {
		return nil
	}
	if !trustedCacheDirectory(c.scanCacheDirectory(), c.Getenv("LOCALAPPDATA")) {
		return unsupported("a scan cache directory that may be untrusted")
	}
	return nil
}

// scanCacheDirectory is cacheDirectory of scan-cache.ts, resolved against the working directory.
func (c *Context) scanCacheDirectory() string {
	root := c.Getenv("LOADWISE_SCAN_CACHE_ROOT")
	if root == "" || !filepath.IsAbs(root) {
		root = c.defaultCacheDirectory()
	}
	directory := filepath.Join(root, "scan-results")
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(c.Options.Cwd, directory)
	}
	return directory
}

// defaultCacheDirectory is defaultCacheDirectory of lib/security/deps/osv.ts.
func (c *Context) defaultCacheDirectory() string {
	home, _ := os.UserHomeDir()
	var base string
	switch runtime.GOOS {
	case "windows":
		base = c.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
	case "darwin":
		base = filepath.Join(home, "Library", "Caches")
	default:
		base = c.Getenv("XDG_CACHE_HOME")
		if base == "" {
			base = filepath.Join(home, ".cache")
		}
	}
	return filepath.Join(base, "loadwise")
}

// trustedCacheDirectory reports whether trustedCacheDirectory of scan-cache-storage.ts surely accepts directory
// without a note: no ancestor another user could replace and, on Windows, inside the user's profile.
func trustedCacheDirectory(directory, localAppData string) bool {
	if !trustedAncestors(directory) {
		return false
	}
	current, missing := directory, []string{}
	for {
		if _, err := os.Lstat(current); err == nil {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
	}
	parent, ok := realpath(current)
	if !ok {
		return false
	}
	canonical := filepath.Join(append([]string{parent}, missing...)...)
	if !insideWindowsProfile(canonical, localAppData) {
		return false
	}
	return canonical == directory || trustedAncestors(canonical)
}

// insideWindowsProfile is the negation of outsideWindowsProfile: true off Windows.
func insideWindowsProfile(canonical, localAppData string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, localAppData} {
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		real, ok := realpath(root)
		if !ok {
			continue
		}
		if !strings.HasSuffix(real, string(filepath.Separator)) {
			real += string(filepath.Separator)
		}
		if strings.HasPrefix(canonical, real) {
			return true
		}
	}
	return false
}

// trustedAncestors is untrustedCacheAncestor(directory) === undefined.
func trustedAncestors(directory string) bool {
	customRoot := filepath.Dir(directory)
	for current := directory; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil {
			isCacheDirectory := current == directory
			if !trustedAncestor(info, isCacheDirectory || current == customRoot, isCacheDirectory) {
				return false
			}
		} else if !os.IsNotExist(err) {
			return false
		}
		if filepath.Dir(current) == current {
			return true
		}
	}
}
