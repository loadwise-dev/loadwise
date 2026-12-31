// Package editorsetup runs `loadwise editor ...` and words the editor setup hint after a check.
package editorsetup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/servicecallsservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// Env is what a command takes from the process that runs it.
type Env struct {
	Cwd         string
	PackageRoot string
	// NodePath and NodeVersion are process.execPath and process.versions.node of the launcher.
	NodePath, NodeVersion string
	Stdin                 io.Reader
	Stdout, Stderr        io.Writer
	Interactive           bool
	// SignalDirectory and RegisteredSignals locate the signal files of listening editors. They are handed in so that the
	// finishing of a check can import this package.
	SignalDirectory   func(root string) (string, bool)
	RegisteredSignals func(directory string) []string
}

func (env *Env) say(format string, values ...any) {
	fmt.Fprintf(env.Stdout, format+"\n", values...)
}

func (env *Env) warn(format string, values ...any) {
	fmt.Fprintf(env.Stderr, format+"\n", values...)
}

type manifest struct {
	name, version, nodeRange string
	engine                   jsv.Value
	hasEngine                bool
	pins                     *jsv.Object
}

func readObject(file string) (*jsv.Object, bool) {
	content, err := observed.ReadFile(file)
	if err != nil {
		return nil, false
	}
	return parseObject(string(content))
}

func parseObject(source string) (*jsv.Object, bool) {
	value, err := jsv.Parse(source)
	object, ok := value.(*jsv.Object)
	return object, err == nil && ok
}

func manifestOf(object *jsv.Object) manifest {
	read := manifest{name: object.Str("name"), version: object.Str("version"), hasEngine: object.Has("loadwiseEngine")}
	if engines := object.Object("engines"); engines != nil {
		read.nodeRange = engines.Str("node")
	}
	if read.hasEngine {
		read.engine = object.Get("loadwiseEngine")
		if engine := object.Object("loadwiseEngine"); engine != nil {
			read.pins = engine.Object("sha256")
		}
	}
	return read
}

// manifest is the package.json of this Loadwise.
func (env *Env) manifest() (manifest, error) {
	object, ok := readObject(filepath.Join(env.PackageRoot, "package.json"))
	if !ok {
		return manifest{}, fmt.Errorf("Cannot read %s", filepath.Join(env.PackageRoot, "package.json"))
	}
	return manifestOf(object), nil
}

func (env *Env) cliEntry() string {
	return filepath.Join(env.PackageRoot, "dist", "bin", "loadwise.js")
}

func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

func nodeArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}

func homeDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// isAbsolute is path.isAbsolute, which also takes a rooted path without a drive on Windows.
func isAbsolute(path string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(path, "/")
	}
	return filepath.IsAbs(path) || strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/")
}

// resolve is path.resolve(base, path) for an absolute base.
func resolve(base, path string) string {
	switch {
	case filepath.IsAbs(path):
		return filepath.Clean(path)
	case isAbsolute(path):
		return filepath.Clean(filepath.VolumeName(base) + path)
	}
	return filepath.Join(base, path)
}

// absoluteSetting is the value of an environment setting that names an absolute path, else "".
func absoluteSetting(name string) string {
	if value := os.Getenv(name); value != "" && isAbsolute(value) {
		return value
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func pathEntries() []string {
	value, set := os.LookupEnv("PATH")
	if !set {
		return nil
	}
	return strings.Split(value, string(os.PathListSeparator))
}

func absolutePathEntries() []string {
	return slices.DeleteFunc(pathEntries(), func(entry string) bool { return !isAbsolute(entry) })
}

func exists(path string) bool {
	_, err := observed.Stat(path)
	return err == nil
}

func isFile(path string) bool {
	info, err := observed.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isDirectory(path string) bool {
	info, err := observed.Stat(path)
	return err == nil && info.IsDir()
}

// isLink is lstat().isSymbolicLink(), which Node also answers for a Windows junction.
func isLink(path string) bool { return fixwrite.IsLink(path) }

// accessibleFile: a denied PATH entry must not hide a later working installation.
func accessibleFile(path string, executable bool) bool {
	info, err := observed.Stat(path)
	if err != nil || !info.Mode().IsRegular() || (!executable && info.Size() == 0) {
		return false
	}
	if executable && runtime.GOOS != "windows" {
		return info.Mode().Perm()&0o111 != 0
	}
	file, err := observed.Open(path)
	if err != nil {
		return false
	}
	return file.Close() == nil
}

func realpath(path string) (string, error) { return observed.Realpath(path) }

func semverValid(text string) (string, bool) { return servicecallsservice.SemverVersion(text) }

func semverCompare(left, right string) int {
	order, _ := servicecallsservice.SemverCompare(left, right)
	return order
}
