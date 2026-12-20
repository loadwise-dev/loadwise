// Port of lib/security/deps/osv.ts.
package secmisc

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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

// ErrVulnerabilityLookupNodeOnly is the explicit unsupported reply of FindVulnerabilities.
var ErrVulnerabilityLookupNodeOnly = errors.New("the OSV vulnerability lookup runs only in the Node security checker; the Go engine receives program jobs, never lockfile facts")

// FindVulnerabilities is not ported: the OSV lookup belongs to the dependency scan (`loadwise sec deps`, `--online`),
// which Node runs for the whole checker outside program jobs, with the network, the process environment and a
// writable cache that context.FS() does not offer. It always returns ErrVulnerabilityLookupNodeOnly.
func FindVulnerabilities(fileSystem vfs.FS, packages []model.PackageVersion, options model.VulnerabilityLookupOptions) (*jskit.Map[string, []model.OsvVulnerability], error) {
	return nil, ErrVulnerabilityLookupNodeOnly
}
