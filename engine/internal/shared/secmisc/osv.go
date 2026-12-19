// Port of lib/security/deps/osv.ts.
package secmisc

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// Looks up pinned versions through the OSV API. Only package identities and versions leave the machine. Answers are
// cached for a day so a repeated run makes no requests.

// DefaultCacheDirectory is the per-user cache folder of the platform, with `loadwise` appended.
func DefaultCacheDirectory() string {
	// os.UserHomeDir reads the environment like os.homedir(); an unresolvable home is an empty string, as no TS caller
	// can tell apart.
	home, _ := os.UserHomeDir()
	var base string
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
	case "darwin":
		base = filepath.Join(home, "Library", "Caches")
	default:
		base = os.Getenv("XDG_CACHE_HOME")
		if base == "" {
			base = filepath.Join(home, ".cache")
		}
	}
	return filepath.Join(base, "loadwise")
}

// PackageKey is `name@version` for npm and `ecosystem:name@version` otherwise.
func PackageKey(entry model.PackageVersion) string {
	// Preserve the npm cache format for existing users.
	if entry.Ecosystem == "" || entry.Ecosystem == model.OsvEcosystemNpm {
		return entry.Name + "@" + entry.Version
	}
	return string(entry.Ecosystem) + ":" + entry.Name + "@" + entry.Version
}

// FindVulnerabilities is not ported: the OSV lookup belongs to the dependency scan (`loadwise sec deps`), which runs
// outside program jobs, and needs the network, the process environment and a writable cache that context.FS() does not
// offer.
// TODO(F-scan-program): Node keeps findVulnerabilities; the Go side never receives lockfile facts.
// It resolves to a map of package identities to their advisories (the TS Promise; err is its
// rejection). `options` is the TS default `{}`.
func FindVulnerabilities(fileSystem vfs.FS, packages []model.PackageVersion, options model.VulnerabilityLookupOptions) (*jskit.Map[string, []model.OsvVulnerability], error) {
	panic(rule.NotPorted("H-sec-misc", "FindVulnerabilities"))
}
