package polyglot

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// The lookup is findAstGrepBinary of lib/shared/system/ast-grep-binary.ts: both sides must name the same packages and
// tell musl from glibc the same way.

// binaryDirectoryVariable names the folder of the ast-grep binary. The launcher sets it under Yarn Plug'n'Play, where
// there is no node_modules folder to walk and only Node can resolve the packages (bin/go-check.ts).
const binaryDirectoryVariable = "LOADWISE_AST_GREP_DIR"

// resolveAstGrepBinary is ast-grep in the platform package installed for the Loadwise package, else in the launcher's
// folder; "" when neither is there. A folder inside a zip archive is not on disk, so it gives nothing.
func resolveAstGrepBinary(packageRoot string) string {
	for _, name := range platformPackages() {
		if binary := binaryIn(findPackage(packageRoot, name)); binary != "" {
			return binary
		}
	}
	return binaryIn(os.Getenv(binaryDirectoryVariable))
}

// binaryIn is the ast-grep binary of an absolute folder, "" when there is none.
func binaryIn(directory string) string {
	if !filepath.IsAbs(directory) {
		return ""
	}
	binary := filepath.Join(directory, binaryFileName())
	if info, err := observed.Stat(binary); err != nil || info.IsDir() {
		return ""
	}
	return binary
}

func binaryFileName() string {
	if runtime.GOOS == "windows" {
		return "ast-grep.exe"
	}
	return "ast-grep"
}

// platformPackages are the npm packages that may hold this platform's binary, the likely one first. On Linux a package
// manager installs the one matching the C library; one that ignores that installs both.
func platformPackages() []string {
	architectures := map[string]string{"amd64": "x64", "arm64": "arm64"}
	architecture := architectures[runtime.GOARCH]
	if architecture == "" {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		return []string{"@ast-grep/cli-darwin-" + architecture}
	case "windows":
		return []string{"@ast-grep/cli-win32-" + architecture + "-msvc"}
	case "linux":
		prefix := "@ast-grep/cli-linux-" + architecture + "-"
		if isMusl() {
			return []string{prefix + "musl", prefix + "gnu"}
		}
		return []string{prefix + "gnu", prefix + "musl"}
	}
	return nil
}

// isMusl is whether this system carries the musl loader or is Alpine.
func isMusl() bool {
	if matches, _ := observed.Glob("/lib/ld-musl-*.so.1"); len(matches) > 0 {
		return true
	}
	_, err := observed.Stat("/etc/alpine-release")
	return err == nil
}

// installedPackage is the real location of a package folder that has a package.json.
func installedPackage(candidate string) (string, bool) {
	info, err := observed.Stat(filepath.Join(candidate, "package.json"))
	if err != nil || info.IsDir() {
		return "", false
	}
	if real, err := observed.Realpath(candidate); err == nil {
		return real, true
	}
	return candidate, true
}

// findPackage is require.resolve(name + "/package.json") from a directory, as the package's real directory.
func findPackage(from string, name string) string {
	directory := from
	for {
		if filepath.Base(directory) != "node_modules" {
			if installed, found := installedPackage(filepath.Join(directory, "node_modules", filepath.FromSlash(name))); found {
				return installed
			}
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return ""
		}
		directory = parent
	}
}
