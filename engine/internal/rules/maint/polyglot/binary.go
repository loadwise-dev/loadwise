package polyglot

import (
	"os"
	"path/filepath"
	"runtime"
)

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
