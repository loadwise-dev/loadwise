package edithook

// Which files the hook checks, and which installed loadwise checks them.

import (
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var (
	sourceExtensions     = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
	jsxExtensions        = []string{".tsx", ".jsx"}
	javaScriptExtensions = []string{".js", ".mjs", ".cjs"}
	// Keep compound HTML templates aligned with shared/frontend-detect.ts.
	markupFile      = regexp.MustCompile(`(?i)\.(?:html?(?:\.(?:jinja2?|j2))?|vue|svelte|astro)$`)
	jsxClosingTag   = regexp.MustCompile(`</|/[\s\v\p{Z}\x{FEFF}]*>`)
	templateKey     = regexp.MustCompile(`\btemplate\b`)
	dockerfileName  = regexp.MustCompile(`(?i)^(?:.+\.)?Dockerfile(?:\..+)?$`)
	sharedPolyglot  = []string{"perf", "rel", "sec"}
	polyglotChecker = map[string][]string{".py": sharedPolyglot, ".go": sharedPolyglot, ".java": sharedPolyglot,
		".cs": sharedPolyglot, ".rs": sharedPolyglot, ".php": {"perf"}, ".rb": {"perf"}, ".kt": {"rel"}, ".kts": {"rel"}}
	nonMigrationDirectories = []string{"node_modules", "dist", "build", "coverage", "fixtures", "__fixtures__", "test", "tests", "__tests__"}
)

// baseName is path.basename.
func baseName(path string) string {
	if runtime.GOOS == "windows" {
		if len(path) >= 2 && path[1] == ':' {
			path = path[2:]
		}
		path = strings.TrimRight(path, `\/`)
		return path[strings.LastIndexAny(path, `\/`)+1:]
	}
	path = strings.TrimRight(path, "/")
	return path[strings.LastIndexByte(path, '/')+1:]
}

// extension is path.extname: a name that only starts with a dot has none.
func extension(path string) string {
	name := baseName(path)
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || name == ".." {
		return ""
	}
	return name[dot:]
}

func isSourceFile(path string) bool {
	return slices.Contains(sourceExtensions, jskit.ToLowerCase(extension(path)))
}

// `Dockerfile.js` or `dockerfile.test.ts` is source code, not a Dockerfile.
func isDockerfile(path string) bool {
	return dockerfileName.MatchString(baseName(path)) && !isSourceFile(path)
}

func isCheckedFile(path string) bool {
	lower := jskit.ToLowerCase(extension(path))
	return isSourceFile(path) || markupFile.MatchString(path) || polyglotChecker[lower] != nil || lower == ".sql" || isDockerfile(path)
}

func exists(path string) bool {
	_, err := observed.Stat(path)
	return err == nil
}

// relative is path.relative(from, to) for two absolute paths.
func relative(from, to string) string {
	result, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	if result == "." {
		return ""
	}
	return result
}

func outsideRoot(relativePath string) bool {
	return relativePath == ".." || strings.HasPrefix(relativePath, ".."+string(filepath.Separator)) || filepath.IsAbs(relativePath)
}

// The session can start in a subdirectory, so look upward for the project the way the launcher does.
func findProjectBoundary(start string) string {
	for directory := start; ; {
		if exists(filepath.Join(directory, "package.json")) || exists(filepath.Join(directory, "node_modules", "loadwise")) ||
			exists(filepath.Join(directory, ".git")) {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return start
		}
		directory = parent
	}
}

type localLoadwise struct{ projectRoot, binary string }

const shebangBytes = 256

// nodeLauncher reports whether the file starts with a Node shebang.
func nodeLauncher(binary string) bool {
	file, err := observed.OpenNonBlocking(binary)
	if err != nil {
		return false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	prefix := make([]byte, shebangBytes)
	count, _ := io.ReadFull(file, prefix)
	firstLine, _, _ := strings.Cut(string(prefix[:count]), "\n")
	return strings.HasPrefix(firstLine, "#!") && strings.Contains(firstLine, "node")
}

var javaScriptFile = regexp.MustCompile(`\.[cm]?js$`)

// Windows cannot execute the POSIX shell shim directly. Resolve its Node entry without invoking a shell.
func windowsPackageEntry(installed string) string {
	root, err := observed.Realpath(installed)
	if err != nil {
		return ""
	}
	content, err := observed.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return ""
	}
	manifest, err := jsv.Parse(string(content))
	if err != nil {
		return ""
	}
	bin := property(manifest, "bin")
	entry, ok := bin.(string)
	if !ok {
		entry, ok = property(bin, "loadwise").(string)
	}
	if !ok || property(manifest, "name") != "loadwise" || filepath.IsAbs(entry) || strings.HasPrefix(entry, `\`) || strings.HasPrefix(entry, "/") {
		return ""
	}
	candidate := filepath.Join(root, entry)
	if outsideRoot(relative(root, candidate)) {
		return ""
	}
	binary, err := observed.Realpath(candidate)
	if err != nil || outsideRoot(relative(root, binary)) || !javaScriptFile.MatchString(binary) {
		return ""
	}
	if info, err := observed.Stat(binary); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return binary
}

func findLocalBinary(start, stop string) *localLoadwise {
	for directory := start; ; {
		if outsideRoot(relative(stop, directory)) {
			return nil
		}
		installed := filepath.Join(directory, "node_modules", "loadwise")
		for _, entry := range []string{"dist/bin/loadwise.js", "bin/loadwise.js"} {
			if binary := filepath.Join(installed, filepath.FromSlash(entry)); exists(binary) {
				return &localLoadwise{directory, binary}
			}
		}
		if candidate := filepath.Join(directory, "node_modules", ".bin", "loadwise"); exists(candidate) {
			if runtime.GOOS != "windows" || nodeLauncher(candidate) {
				return &localLoadwise{directory, candidate}
			}
			if binary := windowsPackageEntry(installed); binary != "" {
				return &localLoadwise{directory, binary}
			}
		}
		parent := filepath.Dir(directory)
		if directory == stop || parent == directory {
			return nil
		}
		directory = parent
	}
}

func isWorkspaceRoot(directory string) bool {
	if exists(filepath.Join(directory, "pnpm-workspace.yaml")) {
		return true
	}
	content, err := observed.ReadFile(filepath.Join(directory, "package.json"))
	if err != nil {
		return false
	}
	manifest, err := jsv.Parse(string(content))
	object, ok := manifest.(*jsv.Object)
	return err == nil && ok && object.Has("workspaces")
}

// findRepositoryRoot is the nearest workspace or git root at or above the folder, or "" outside any repository.
func findRepositoryRoot(start string) string {
	for directory := start; ; directory = filepath.Dir(directory) {
		if exists(filepath.Join(directory, ".git")) || isWorkspaceRoot(directory) {
			return directory
		}
		if filepath.Dir(directory) == directory {
			return ""
		}
	}
}

// A workspace package has its own package.json while npm, yarn and pnpm hoist loadwise to the repository root, so the
// search continues there. Checks still run from the package, where the session and its configuration are.
func findHoistedBinary(packageRoot string) *localLoadwise {
	repositoryRoot := findRepositoryRoot(packageRoot)
	if repositoryRoot == "" || repositoryRoot == packageRoot {
		return nil
	}
	hoisted := findLocalBinary(packageRoot, repositoryRoot)
	if hoisted == nil {
		return nil
	}
	return &localLoadwise{packageRoot, hoisted.binary}
}

func isSQLMigration(file, projectRoot string) bool {
	directory := filepath.Dir(file)
	segments := strings.Split(jskit.ToLowerCase(relative(projectRoot, directory)), string(filepath.Separator))
	if slices.ContainsFunc(segments, func(segment string) bool {
		return strings.HasPrefix(segment, ".") || slices.Contains(nonMigrationDirectories, segment)
	}) {
		return false
	}
	// Use the discovery conventions available beside the edited file without walking the project.
	return slices.Contains(segments, "migrations") || exists(filepath.Join(directory, "meta", "_journal.json"))
}

func mayHaveTemplate(file, lowerExtension string) bool {
	content, err := observed.ReadFile(file)
	if err != nil {
		// Each source checker can report its own coverage even if the optional template probe fails.
		return false
	}
	source := string(content)
	return strings.Contains(source, "@Component") ||
		strings.Contains(source, "@angular/core") && templateKey.MatchString(source) ||
		slices.Contains(javaScriptExtensions, lowerExtension) && strings.Contains(source, "<") && jsxClosingTag.MatchString(source)
}

type check struct {
	args       []string
	fixCommand string
}

func checksForEdit(file, absoluteFile, relativeFile string, isMigration bool) []check {
	lower := jskit.ToLowerCase(extension(file))
	source := isSourceFile(file)
	safe := relativeFile
	if strings.HasPrefix(safe, "-") {
		safe = "./" + safe
	}
	// Scripts can contain inline Angular templates or JSX without a JSX-specific extension.
	accessibility := markupFile.MatchString(file) || slices.Contains(jsxExtensions, lower) || source && mayHaveTemplate(absoluteFile, lower)
	checks := []check{}
	if source {
		for _, checker := range []string{"perf", "sec"} {
			checks = append(checks, check{[]string{checker, safe}, checker})
		}
	}
	if accessibility {
		checks = append(checks, check{[]string{"a11y", safe}, "a11y"})
	}
	if source {
		checks = append(checks, check{[]string{"rel", safe}, "rel"})
		// maint has no explicit-file mode, so scan the uncommitted changes and keep this file's findings.
		checks = append(checks, check{[]string{"maint", "--changed-since", "HEAD"}, "maint"})
	}
	for _, checker := range polyglotChecker[lower] {
		checks = append(checks, check{args: []string{checker, "polyglot", safe}})
	}
	if isMigration {
		checks = append(checks, check{args: []string{"rel", "migrations", safe}})
	}
	if isDockerfile(file) {
		checks = append(checks, check{args: []string{"sec", "dockerfile", safe}})
	}
	return checks
}
