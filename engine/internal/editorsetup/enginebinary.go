package editorsetup

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path/filepath"
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func engineExecutable() string {
	if runtime.GOOS == "windows" {
		return "loadwise-engine.exe"
	}
	return "loadwise-engine"
}

// engineBinary is the read-only, not-required resolveEngineBinary of lib/shared/system/engine-binary.ts: the engine a
// Loadwise install at root starts, or false. overrides says whether LOADWISE_ENGINE_BINARY counts.
func (env *Env) engineBinary(root string, override string, overridden bool) (string, bool) {
	if overridden {
		absolute := resolve(env.Cwd, override)
		return absolute, override != "" && isFile(absolute)
	}
	if built := filepath.Join(root, "engine", "bin", engineExecutable()); isFile(built) {
		return built, true
	}
	return installedEngine(root)
}

// installedEngine is the binary of the engine package installed for this platform, when it is the one the Loadwise at
// root pins.
func installedEngine(root string) (string, bool) {
	platform := nodePlatform() + "-" + nodeArch()
	name := "@loadwise/engine-" + platform
	folder, ok := resolvePackage(root, name)
	if !ok {
		return "", false
	}
	own, ownRead := readObject(filepath.Join(root, "package.json"))
	installed, installedRead := readObject(filepath.Join(folder, "package.json"))
	if !ownRead || !installedRead || installed.Str("name") != name || installed.Str("version") != own.Str("version") {
		return "", false
	}
	binary := filepath.Join(folder, "bin", engineExecutable())
	pins := manifestOf(own).pins
	if !isFile(binary) || pins == nil {
		return "", false
	}
	pinned, ok := pins.String(platform)
	if !ok || hashFile(binary) != pinned {
		return "", false
	}
	return binary, true
}

// resolvePackage finds the folder of a package as Node does from root: in the node_modules of each folder above it.
func resolvePackage(root, name string) (string, bool) {
	if real, err := realpath(root); err == nil {
		root = real
	}
	for folder := root; ; folder = filepath.Dir(folder) {
		candidate := filepath.Join(folder, "node_modules", filepath.FromSlash(name))
		if isFile(filepath.Join(candidate, "package.json")) {
			if real, err := realpath(candidate); err == nil {
				return real, true
			}
			return candidate, true
		}
		if folder == filepath.Dir(folder) {
			return "", false
		}
	}
}

func hashFile(path string) string {
	file, err := observed.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return ""
	}
	return hex.EncodeToString(digest.Sum(nil))
}
