package polyglot

import (
	"os"
	"path/filepath"
	"runtime"
)

// binaryDirectoryVariable names the folder of the ast-grep binary. The launcher sets it under Yarn Plug'n'Play, where
// there is no node_modules folder to walk and only Node can resolve the packages (bin/go-check.ts).
const binaryDirectoryVariable = "LOADWISE_AST_GREP_DIR"

// resolveAstGrepBinary is the installed ast-grep, else the one in the launcher's folder. A folder inside a zip archive
// is not on disk, so it gives nothing.
func resolveAstGrepBinary(packageRoot string) string {
	if binary := installedAstGrepBinary(packageRoot); binary != "" {
		return binary
	}
	directory := os.Getenv(binaryDirectoryVariable)
	if !filepath.IsAbs(directory) {
		return ""
	}
	binary := filepath.Join(directory, binaryFileName())
	if info, err := os.Stat(binary); err != nil || info.IsDir() {
		return ""
	}
	return binary
}

// binaryFileName is binaryName of @ast-grep/cli/postinstall.js.
func binaryFileName() string {
	if runtime.GOOS == "windows" {
		return "ast-grep.exe"
	}
	return "ast-grep"
}

// platformPackage is detectPackageName of @ast-grep/cli/postinstall.js. On Linux the C library decides between the
// gnu and musl builds; musl systems carry the musl loader.
func platformPackage() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "@ast-grep/cli-darwin-arm64"
	case "darwin/amd64":
		return "@ast-grep/cli-darwin-x64"
	case "linux/arm64":
		return "@ast-grep/cli-linux-arm64-" + linuxLibc()
	case "linux/amd64":
		return "@ast-grep/cli-linux-x64-" + linuxLibc()
	case "windows/arm64":
		return "@ast-grep/cli-win32-arm64-msvc"
	case "windows/386":
		return "@ast-grep/cli-win32-ia32-msvc"
	case "windows/amd64":
		return "@ast-grep/cli-win32-x64-msvc"
	}
	return ""
}

func linuxLibc() string {
	if matches, _ := filepath.Glob("/lib/ld-musl-*.so.1"); len(matches) > 0 {
		return "musl"
	}
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return "musl"
	}
	return "gnu"
}
