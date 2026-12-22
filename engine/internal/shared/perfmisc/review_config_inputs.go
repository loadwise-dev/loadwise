// Port of lib/performance/engine/review-config-inputs.ts.
package perfmisc

import (
	pathpkg "path"
	"slices"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const configByteLimit = 1024 * 1024
const noInputs = 18003

// DirectoryEntries is the DirectoryEntries type of lib/shared/fix/fix-project-membership.ts (stays in Node).
type DirectoryEntries struct {
	Files       []string
	Directories []string
}

// boundedConfigHost is the host object of the TypeScript: the file system with the reads of the config parse
// answered from the bounded, first-party inventory. The embedded file system answers everything the parse does not
// override (`...ts.sys`).
type boundedConfigHost struct {
	vfs.FS
	allowed     func(file string) bool
	directories map[string]DirectoryEntries
	readFile    func(file string) (string, bool)
}

func (host *boundedConfigHost) FileExists(file string) bool { return host.allowed(file) }

func (host *boundedConfigHost) DirectoryExists(directory string) bool {
	_, known := host.directories[resolvePath(directory)]
	return known
}

func (host *boundedConfigHost) ReadFile(file string) (string, bool) { return host.readFile(file) }

// GetAccessibleEntries is the `getEntries` callback of matchFiles.
func (host *boundedConfigHost) GetAccessibleEntries(directory string) vfs.Entries {
	entries := host.directories[resolvePath(directory)]
	return vfs.Entries{Files: entries.Files, Directories: entries.Directories}
}

// Realpath is the `realpath` callback of matchFiles: `(file) => path.resolve(file)`.
func (host *boundedConfigHost) Realpath(file string) string { return resolvePath(file) }

// configHost is the tsoptions.ParseConfigHost over the bounded file system.
type configHost struct {
	fileSystem       *boundedConfigHost
	currentDirectory string
}

func (host *configHost) GetCurrentDirectory() string { return host.currentDirectory }

func (host *configHost) FS() vfs.FS { return host.fileSystem }

// resolvePath is path.resolve(file) for an absolute path, with forward slashes.
func resolvePath(file string) string {
	return pathpkg.Clean(system.NormalizeSlashes(file))
}

// ConfigInputs re-reads config via the compiler's resolver, including arbitrarily named inherited configs. Directory
// reads see the already bounded, first-party inventory rather than walking the disk. The result is nil where
// TypeScript returns undefined.
// TODO(F-scan-program): readBoundedFixText stays in Node; the Go side reads the bounded text itself, through the file
// system so the read is recorded.
func ConfigInputs(fileSystem vfs.FS, config string, directories *jskit.Map[string, DirectoryEntries], expectedSources *jskit.Set[string]) (inputs *jskit.Map[string, string]) {
	// The TypeScript compiler reports no path normalisation of the keys: both engines resolve them the same way.
	inventory := map[string]DirectoryEntries{}
	directories.Each(func(directory string, entries DirectoryEntries) { inventory[resolvePath(directory)] = entries })
	expected := map[string]bool{}
	for _, source := range expectedSources.Values() {
		expected[resolvePath(source)] = true
	}
	reads := jskit.NewMap[string, string]()
	remaining := configByteLimit
	allowed := func(file string) bool {
		entries, known := inventory[resolvePath(pathpkg.Dir(resolvePath(file)))]
		return known && slices.Contains(entries.Files, pathpkg.Base(resolvePath(file)))
	}
	readFile := func(file string) (string, bool) {
		filename := resolvePath(file)
		if !allowed(filename) {
			return "", false
		}
		if previous, known := reads.Get(filename); known {
			return previous, true
		}
		text, ok := readBoundedFixText(fileSystem, filename, remaining)
		if !ok {
			return "", false
		}
		remaining -= len(text)
		reads.Set(filename, text)
		return text, true
	}
	// TODO(F-scan-program): ts.sys.getCurrentDirectory() is the scan's working directory, which the config's own
	// folder stands in for; the compiler resolves the config's `extends` and `include` against the config's folder.
	host := &configHost{
		currentDirectory: pathpkg.Dir(resolvePath(config)),
		fileSystem: &boundedConfigHost{
			FS:          fileSystem,
			allowed:     allowed,
			directories: inventory,
			readFile:    readFile,
		},
	}
	// An incomplete read set cannot justify a reviewed edit.
	defer func() {
		if recover() != nil {
			inputs = nil
		}
	}()
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(config, &core.CompilerOptions{}, nil, host, nil)
	tsconfig.Tolerate(parsed, config, host.FS(), host.GetCurrentDirectory())
	// A nil result is the unrecoverable diagnostic (`failed`) or no result at all.
	if parsed == nil || len(parsed.ProjectReferences()) > 0 {
		return nil
	}
	for _, diagnostic := range parsed.Errors {
		if diagnostic.Code() != noInputs {
			return nil
		}
	}
	// The live config cannot broaden the source set beyond the compiler snapshot.
	for _, file := range parsed.FileNames() {
		if coresyntaxast.IsSourceInput(file) && !expected[resolvePath(file)] {
			return nil
		}
	}
	if reads.Has(resolvePath(config)) {
		return reads
	}
	return nil
}

// readBoundedFixText is readBoundedFixText of lib/shared/fix/read-fix-text.ts: the text of a regular file of at most
// maximumBytes that is valid UTF-8. The bytes are read as they are on disk (vfs.FS.ReadFile drops a byte order mark
// and decodes UTF-16, which the TypeScript does not).
// TODO(F-scan-program): the TypeScript opens the file itself and checks the file type and growth on the descriptor.
func readBoundedFixText(fileSystem vfs.FS, file string, maximumBytes int) (string, bool) {
	bytes, ok := rule.ReadFileBytes(fileSystem, file)
	if !ok || len(bytes) > maximumBytes || !utf8.Valid(bytes) {
		return "", false
	}
	return string(bytes), true
}
