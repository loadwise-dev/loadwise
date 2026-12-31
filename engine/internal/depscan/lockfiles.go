package depscan

// Finds a project's lockfile and reads what lies outside its text. Lockfiles are parsed by internal/rules/sec/depslock.
// A private-registry identity is left out there and never sent.

import (
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depslock"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Larger lockfiles are refused by depslock; they are not read at all.
const maxLockfileBytes = 128 << 20

// notes are the coverage notes of one lookup, in order, each keyed one once.
type notes struct {
	text strings.Builder
	seen map[string]bool
}

func (collected *notes) Note(line string) { collected.text.WriteString(line + "\n") }

func (collected *notes) NoteOnce(key, line string) {
	if collected.seen[key] {
		return
	}
	if collected.seen == nil {
		collected.seen = map[string]bool{}
	}
	collected.seen[key] = true
	collected.Note(line)
}

// lockfile is a found lockfile: filename is its native path, root the native folder that holds it.
type lockfile struct {
	secfiles.Lockfile
	root, filename string
}

func findLockfile(directory string) (lockfile, bool) {
	found, ok := secfiles.FindLockfile(observed.FS(), system.NormalizeSlashes(directory))
	if !ok {
		return lockfile{}, false
	}
	root := filepath.FromSlash(found.Root)
	return lockfile{found, root, filepath.Join(root, found.File)}, true
}

// noteSkippedNewerLockfiles names the lockfiles beside the chosen one, whose packages get no advisory lookup.
func noteSkippedNewerLockfiles(location lockfile, sink *notes) {
	if location.SkippedNested != "" {
		nested := filepath.FromSlash(location.SkippedNested)
		coveragenotes.NoteOnce(sink, location.filename+":skipped:"+nested, "Note: dependency advice used the workspace lockfile "+
			location.filename+". The nearer "+nested+" was not checked.")
	}
	var skipped []string
	for _, kind := range secfiles.NewerLockfiles {
		if kind.Manager != location.Manager && sharedcore.SafeExists(observed.FS(), system.NormalizeSlashes(filepath.Join(location.root, kind.File))) {
			skipped = append(skipped, kind.File)
		}
	}
	if len(skipped) == 0 {
		return
	}
	verb := "were"
	if len(skipped) == 1 {
		verb = "was"
	}
	coveragenotes.NoteOnce(sink, location.filename+":skipped-lockfiles", "Note: dependency advice read only "+location.filename+
		"; "+strings.Join(skipped, " and ")+" in the same folder "+verb+" not checked.")
}

// readManifest is the text JSON.stringify gives the root package.json; nil when it cannot be read.
func readManifest(directory string, sink *notes) json.RawMessage {
	file := filepath.Join(directory, "package.json")
	content, err := observed.ReadFile(file)
	code := ""
	if err != nil {
		code = system.ErrorCode(err)
		if info, statErr := observed.Stat(file); statErr == nil && info.IsDir() {
			code = "EISDIR"
		}
	} else {
		parsed, parseErr := jsv.Parse(strings.TrimPrefix(system.DecodeUTF8(content), "\uFEFF"))
		if parseErr == nil {
			text, _ := jsv.Stringify(parsed, 0)
			return json.RawMessage(text)
		}
		code = "SyntaxError"
	}
	// A directory without package.json is expected; one that cannot be read or parsed loses its direct marks.
	coveragenotes.NoteUnreadable(sink, coveragenotes.UnreadableNote{Code: code, Location: file,
		Consequence: "direct dependencies there were not marked"})
	return nil
}

var registryOverride = jsre.MustCompile(`^[^\S\r\n\u2028\u2029]*(?:@[^:\s]+:)?registry\s*=`, "im")

func npmrcOverridesRegistry(file string) bool {
	content, err := observed.ReadFile(file)
	if err != nil {
		code := system.ErrorCode(err)
		return code != "ENOENT" && code != "ENOTDIR"
	}
	return registryOverride.Test(system.DecodeUTF8(content))
}

func denoUsesDefaultRegistry(root string, getenv func(string) string) bool {
	home, _ := os.UserHomeDir()
	// A lock without an explicit tarball does not establish the registry when either npmrc can override it.
	return getenv("NPM_CONFIG_REGISTRY") == "" && getenv("npm_config_registry") == "" &&
		!npmrcOverridesRegistry(filepath.Join(root, ".npmrc")) && !npmrcOverridesRegistry(filepath.Join(home, ".npmrc"))
}

func bunUsesDefaultRegistry(root string, getenv func(string) string) bool {
	home, _ := os.UserHomeDir()
	configHome := home
	if configured := getenv("XDG_CONFIG_HOME"); configured != "" && filepath.IsAbs(configured) {
		configHome = configured
	}
	userNpmrc := filepath.Join(configHome, ".npmrc")
	configuredNpmrc := getenv("NPM_CONFIG_USERCONFIG")
	if configuredNpmrc != "" {
		userNpmrc = configuredNpmrc
		if !filepath.IsAbs(userNpmrc) {
			userNpmrc = filepath.Join(root, userNpmrc)
		}
	}
	exists := func(file string) bool { return sharedcore.SafeExists(observed.FS(), system.NormalizeSlashes(file)) }
	// An empty lockfile entry carries no provenance when Bun's default or scoped registry can be overridden.
	return getenv("BUN_CONFIG_REGISTRY") == "" && getenv("NPM_CONFIG_REGISTRY") == "" && getenv("npm_config_registry") == "" &&
		!exists(filepath.Join(root, "bunfig.toml")) && !exists(filepath.Join(configHome, ".bunfig.toml")) &&
		!npmrcOverridesRegistry(filepath.Join(root, ".npmrc")) && !npmrcOverridesRegistry(userNpmrc) &&
		(configHome == home || configuredNpmrc != "" || !npmrcOverridesRegistry(filepath.Join(home, ".npmrc")))
}

// openFailure is the message Node gives a file it cannot read.
func openFailure(file string, err error) error {
	if info, statErr := observed.Stat(file); statErr == nil && info.IsDir() {
		return errors.New("EISDIR: illegal operation on a directory, read")
	}
	switch code := system.ErrorCode(err); {
	case code == "EPERM":
		return fmt.Errorf("EPERM: operation not permitted, open '%s'", file)
	case code == "EACCES":
		return fmt.Errorf("EACCES: permission denied, open '%s'", file)
	case code == "EBUSY":
		return fmt.Errorf("EBUSY: resource busy or locked, open '%s'", file)
	case errors.Is(err, iofs.ErrNotExist):
		return fmt.Errorf("ENOENT: no such file or directory, open '%s'", file)
	}
	return err
}

type lockPackage struct {
	name, version jsv.Value
	ecosystem     string
	line          float64
	direct, dev   bool
	patched       bool
	reachability  string
	declarations  []declaration
	traces        []*pathTrace
}

type declaration struct {
	directory, name string
}

type pathTrace struct {
	project, location, identity string
	previous                    *pathTrace
}

// read is what one lockfile pins. skipped counts the identities that could not be checked, onPurpose those that are
// never sent to the service.
type read struct {
	packages  []lockPackage
	skipped   int
	onPurpose int
}

// readLockfilePackages lists what the lockfile pins. Every failure is an error: a lockfile that was not read must
// never look like one without vulnerable packages.
func readLockfilePackages(location lockfile, directory string, getenv func(string) string, sink *notes) (read, error) {
	info, err := observed.Stat(location.filename)
	if err != nil {
		return read{}, openFailure(location.filename, err)
	}
	if info.Size() > maxLockfileBytes {
		return read{}, fmt.Errorf("%s is larger than %d MiB; its packages were not checked.", location.File, maxLockfileBytes>>20)
	}
	content, err := observed.ReadFile(location.filename)
	if err != nil {
		return read{}, openFailure(location.filename, err)
	}
	text := system.DecodeUTF8(content)
	noteSkippedNewerLockfiles(location, sink)
	if location.Format == "bun-binary" {
		return read{}, errors.New("Legacy bun.lockb is not supported; run bun install --save-text-lockfile --frozen-lockfile --lockfile-only to produce bun.lock.")
	}
	request := depslock.Request{Format: location.Format, Text: text, Root: location.root, Name: location.File,
		DefaultRegistry: location.Format == "deno" && denoUsesDefaultRegistry(location.root, getenv) ||
			location.Format == "bun" && bunUsesDefaultRegistry(location.root, getenv),
		Registries: configuredRegistries(location.Format, text, location.root, directory, getenv)}
	if location.Format == "yarn" {
		request.Manifest = readManifest(location.root, sink)
	}
	result, err := depslock.Read(request)
	if err != nil {
		return read{}, err
	}
	if result.InvalidJSON {
		if syntax := lwconfig.JSONSyntaxError(text); syntax != nil {
			return read{}, syntax
		}
		return read{}, errors.New(location.filename + " could not be read; its packages were not checked.")
	}
	// The packages keep the lockfile's own JSON values, as Node received them.
	encoded, err := json.Marshal(result)
	if err != nil {
		return read{}, err
	}
	parsed, err := jsv.Parse(string(encoded))
	if err != nil {
		return read{}, err
	}
	answer := parsed.(*jsv.Object)
	pinned := linkTraces(answer)
	noteSkippedIdentities(location, answer.Object("skipped"), sink)
	noteNeverSent(location, pinned, sink)
	return pinned, nil
}

// noteNeverSent counts the packages that are kept from the service on purpose, which is not a gap in the check.
func noteNeverSent(location lockfile, pinned read, sink *notes) {
	if pinned.onPurpose == 0 {
		return
	}
	noun := "packages"
	if pinned.onPurpose == 1 {
		noun = "package"
	}
	message := fmt.Sprintf("Note: not looked up, and never sent: %d %s from git, URLs, files or private registries in %s.",
		pinned.onPurpose, noun, location.filename)
	if len(pinned.packages) == 0 && pinned.skipped == 0 {
		message = fmt.Sprintf("Note: nothing was looked up in %s: every package (%d) is from git, a URL, a file or a private registry, which are never sent.",
			location.filename, pinned.onPurpose)
	}
	coveragenotes.NoteOnce(sink, location.filename+":"+location.Format+"-never-sent", message)
}

func noteSkippedIdentities(location lockfile, skipped *jsv.Object, sink *notes) {
	jsr, _ := skipped.Int("jsr")
	links, _ := skipped.Int("url")
	other, _ := skipped.Int("other")
	if jsr+links+other == 0 {
		return
	}
	var message string
	switch location.Format {
	case "cargo":
		message = fmt.Sprintf("Note: %d unqueried Cargo identities in %s were replaced, non-public or unresolved.", other, location.filename)
	case "deno":
		message = fmt.Sprintf("Note: dependency advice skipped %d JSR, %d URL and %d non-public-registry or unresolved npm identities in %s.",
			jsr, links, other, location.filename)
	case "bun", "npm", "pnpm", "yarn":
		message = fmt.Sprintf("Note: dependency advice skipped %d non-public-registry or unresolved identities in %s.", other, location.filename)
	default:
		return
	}
	coveragenotes.NoteOnce(sink, location.filename+":"+location.Format+"-advisory-inputs", message)
}

// linkTraces reads the packages; chains share their beginnings, and a copy is listed after the one that depends on it.
func linkTraces(answer *jsv.Object) read {
	table, _ := answer.Array("traces")
	traces := make([]*pathTrace, len(table))
	for index, item := range table {
		entry := item.(*jsv.Object)
		traces[index] = &pathTrace{project: entry.Str("project"), location: entry.Str("location"), identity: entry.Str("identity")}
		if previous, _ := entry.Int("previous"); previous >= 0 && previous < index {
			traces[index].previous = traces[previous]
		}
	}
	skipped := answer.Object("skipped")
	jsr, _ := skipped.Int("jsr")
	links, _ := skipped.Int("url")
	other, _ := skipped.Int("other")
	onPurpose, _ := skipped.Int("onPurpose")
	result := read{skipped: jsr + links + other, onPurpose: onPurpose}
	items, _ := answer.Array("packages")
	for _, item := range items {
		entry := item.(*jsv.Object)
		pinned := lockPackage{name: entry.Get("name"), version: entry.Get("version"), ecosystem: "npm",
			direct: jsv.Truthy(entry.Get("direct")), dev: jsv.Truthy(entry.Get("dev")),
			patched: jsv.Truthy(entry.Get("patched")), reachability: entry.Str("productionReachability")}
		if ecosystem := entry.Str("ecosystem"); ecosystem != "" {
			pinned.ecosystem = ecosystem
		}
		pinned.line, _ = entry.Number("line")
		declared, _ := entry.Array("declarations")
		for _, value := range declared {
			made := value.(*jsv.Object)
			pinned.declarations = append(pinned.declarations, declaration{made.Str("directory"), made.Str("name")})
		}
		positions, _ := entry.Array("traces")
		for _, position := range positions {
			if index := int(position.(float64)); index >= 0 && index < len(traces) {
				pinned.traces = append(pinned.traces, traces[index])
			}
		}
		result.packages = append(result.packages, pinned)
	}
	return result
}

type manifestPlace struct {
	file string
	line int
}

// manifestLocator finds the line of a package.json that declares a dependency, inside the lockfile's folder only.
func manifestLocator(root string) func(declarations []declaration) (manifestPlace, bool) {
	var realRoot string
	manifests := map[string][]string{}
	lines := func(file string) []string {
		if realRoot == "" {
			resolved, err := observed.Realpath(root)
			if err != nil {
				return nil
			}
			realRoot = resolved
		}
		resolved, err := observed.Realpath(file)
		if err != nil || !system.IsPathInside(realRoot, resolved) {
			return nil
		}
		// Missing and unreadable manifests fall back to the lockfile.
		content, err := observed.ReadFile(resolved)
		if err != nil {
			return nil
		}
		split := strings.Split(system.DecodeUTF8(content), "\n")
		for index := range split[:len(split)-1] {
			split[index] = strings.TrimSuffix(split[index], "\r")
		}
		return split
	}
	return func(declarations []declaration) (manifestPlace, bool) {
		for _, declared := range declarations {
			file := filepath.Join(declared.directory, "package.json")
			content, known := manifests[file]
			if !known {
				content = lines(file)
				manifests[file] = content
			}
			needle := jskit.JSONStringify(declared.name) + ":"
			index := slices.IndexFunc(content, func(line string) bool { return strings.HasPrefix(jskit.TrimStart(line), needle) })
			if index >= 0 {
				return manifestPlace{file, index + 1}, true
			}
		}
		return manifestPlace{}, false
	}
}
