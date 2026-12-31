package depslock

import (
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	npmLineKey          = regexp.MustCompile(`^[` + jsSpace + `]*"((?:[^"]+/)?node_modules/[^"]+)":[` + jsSpace + `]*\{`)
	npmInstalledPackage = regexp.MustCompile(`(?:^|/)node_modules/((?:@[^/]+/)?[^/]+)$`)
	npmDependencyName   = regexp.MustCompile(`^(?:@[^/]+/)?[^/]+$`)
	relativePathSegment = regexp.MustCompile(`(?:^|/)\.{1,2}$`)
	manifestFields      = []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}
	errTooDeep          = errors.New("The lockfile nests packages too deeply to read; its packages were not checked.")
)

// resolvePath is path.resolve(root, segment) for an absolute root.
func resolvePath(root, segment string) string {
	if segment == "" {
		return filepath.Clean(root)
	}
	if filepath.Separator == '/' {
		if strings.HasPrefix(segment, "/") {
			return filepath.Clean(segment)
		}
		return filepath.Join(root, segment)
	}
	native := filepath.FromSlash(segment)
	volume := filepath.VolumeName(native)
	rest := native[len(volume):]
	switch {
	case len(volume) > 2:
		return filepath.Clean(native)
	case volume != "" && (strings.HasPrefix(rest, `\`) || !strings.EqualFold(volume, filepath.VolumeName(root))):
		// Another drive's relative path has no known directory there but its root.
		return filepath.Clean(volume + `\` + rest)
	case volume != "":
		// The drive letter keeps the segment's spelling, as in Node.
		return filepath.Join(volume+root[len(filepath.VolumeName(root)):], rest)
	case strings.HasPrefix(native, `\`):
		return filepath.Clean(filepath.VolumeName(root) + native)
	}
	return filepath.Join(root, native)
}

// posixDirname is path.posix.dirname, which unlike Go's path.Dir leaves the rest of the path as written.
func posixDirname(location string) string {
	trimmed := strings.TrimRight(location, "/")
	slash := strings.LastIndexByte(trimmed, '/')
	switch {
	case trimmed == "" && location != "":
		return "/"
	case slash < 0:
		return "."
	case slash == 0:
		return "/"
	case slash == 1 && location[0] == '/':
		return "//"
	}
	return trimmed[:slash]
}

// posixJoin is path.posix.join of non-empty-or-empty parts, which keeps a trailing slash.
func posixJoin(parts ...string) string {
	joined := strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), "/")
	cleaned := path.Clean(joined)
	if strings.HasSuffix(joined, "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

type npmLock struct {
	entries object
}

// location finds the nearest installed copy of `name` seen from `directory`.
func (lock npmLock) location(directory, name string) (string, bool, error) {
	if strings.Count(directory, "/") > maxInstallDepth {
		return "", false, errTooDeep
	}
	parent := directory
	if parent == "" {
		parent = "."
	}
	for {
		location := posixJoin(parent, "node_modules", name)
		if lock.entries.Has(location) {
			return location, true, nil
		}
		if parent == "." || parent == posixDirname(parent) {
			return "", false, nil
		}
		parent = posixDirname(parent)
	}
}

func (lock npmLock) dependencyNames(entry any, fields ...string) []string {
	names := []string{}
	seen := map[string]bool{}
	for _, fieldName := range fields {
		keys, _ := entries(member(entry, fieldName))
		for _, name := range keys {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

type owners struct {
	locations   []string
	directories map[string][]string
}

// manifestOwners resolves each project manifest's declarations to the nearest installed copy, hoisted ones included.
func (lock npmLock) manifestOwners(root string) (owners, error) {
	found := owners{directories: map[string][]string{}}
	directories, manifests := entries(lock.entries)
	for index, directory := range directories {
		if directory != "" && slices.ContainsFunc(strings.Split(directory, "/"), func(part string) bool {
			return part == "" || part == ".." || part == "node_modules"
		}) {
			continue
		}
		absolute := resolvePath(root, directory)
		if !system.IsPathInsideOrEqual(root, absolute) {
			continue
		}
		for _, name := range lock.dependencyNames(manifests[index], manifestFields...) {
			location, installed, err := lock.location(directory, name)
			if err != nil {
				return owners{}, err
			}
			if !installed {
				continue
			}
			if _, known := found.directories[location]; !known {
				found.locations = append(found.locations, location)
			}
			found.directories[location] = append(found.directories[location], absolute)
		}
	}
	return found, nil
}

// eachInstalled visits the installed copy, seen from directory, of every name that is safe to resolve.
func (lock npmLock) eachInstalled(directory string, names []string, visit func(location string)) error {
	for _, name := range names {
		if !npmDependencyName.MatchString(name) || relativePathSegment.MatchString(name) {
			continue
		}
		location, installed, err := lock.location(directory, name)
		if err != nil {
			return err
		}
		if installed {
			visit(location)
		}
	}
	return nil
}

// traces walks each installed location once, keeping the copy it was reached from.
func (collected *collection) traces(lock npmLock, declared owners, root string) (map[string]int, error) {
	reached := map[string]int{}
	record := func(location, project string, previous int) {
		if _, found := reached[location]; found {
			return
		}
		entry := member(lock.entries, location)
		installed := npmInstalledPackage.FindStringSubmatch(location)
		if installed == nil || truthy(member(entry, "link")) || !truthy(member(entry, "version")) {
			return
		}
		name := member(entry, "name")
		if name == nil {
			name = installed[1]
		}
		reached[location] = len(collected.result.Traces)
		collected.result.Traces = append(collected.result.Traces, Trace{Project: project, Location: location, Identity: text(name) + "@" + text(member(entry, "version")), Previous: previous})
	}
	for _, location := range declared.locations {
		project := system.RelativePosix(root, declared.directories[location][0])
		if project == "" || project == "." {
			project = "."
		}
		record(location, project, -1)
	}
	for index := 0; index < len(collected.result.Traces); index++ {
		parent := collected.result.Traces[index]
		entry := member(lock.entries, parent.Location)
		peerDirectory := npmInstalledPackage.ReplaceAllLiteralString(parent.Location, "")
		for _, edges := range []struct {
			directory string
			fields    []string
		}{{parent.Location, []string{"dependencies", "optionalDependencies"}}, {peerDirectory, []string{"peerDependencies"}}} {
			err := lock.eachInstalled(edges.directory, lock.dependencyNames(entry, edges.fields...), func(location string) {
				record(location, parent.Project, index)
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return reached, nil
}

func (collected *collection) readNpm(request Request) error {
	parsed, err := parseJSON(request.Text)
	if err != nil {
		return err
	}
	lockFile, ok := parsed.(object)
	if !ok {
		return errors.New("Expected a package lock object.")
	}
	packageMap := member(lockFile, "packages")
	version, hasVersion := field(lockFile, "lockfileVersion")
	if !truthy(packageMap) || (version != 2.0 && version != 3.0) {
		shown := "unknown"
		if hasVersion && version != nil {
			shown = text(version)
		}
		return errors.New(request.Name + " lockfileVersion " + shown + " is not supported; use npm lockfile version 2 or 3.")
	}
	installs, ok := packageMap.(object)
	if ok {
		_, values := entries(installs)
		ok = !slices.ContainsFunc(values, func(value any) bool { _, record := value.(object); return !record })
	}
	if !ok {
		return errors.New("Expected package lock entries to be objects.")
	}
	lines := lineIndex(request.Text, npmLineKey)
	lock := npmLock{entries: installs}
	declared, err := lock.manifestOwners(request.Root)
	if err != nil {
		return err
	}
	reached, err := collected.traces(lock, declared, request.Root)
	if err != nil {
		return err
	}
	locations, values := entries(installs)
	for index, location := range locations {
		entry := values[index]
		installed := npmInstalledPackage.FindStringSubmatch(location)
		entryVersion := member(entry, "version")
		if installed == nil || truthy(member(entry, "link")) || !truthy(entryVersion) {
			continue
		}
		name := member(entry, "name")
		if name == nil {
			name = installed[1]
		}
		resolved, _ := member(entry, "resolved").(string)
		from := fromOutside
		if namesRelease(text(name), text(entryVersion)) {
			from = collected.registries.addressSource(text(name), resolved)
		}
		if !collected.keeps(from, text(name)+"@"+text(entryVersion)) {
			continue
		}
		directories := declared.directories[location]
		added := &Package{
			Name: rawJSON(name), Version: rawJSON(entryVersion), identity: text(name) + "@" + text(entryVersion),
			Direct: len(directories) > 0, Dev: member(entry, "dev") == true, Line: lineOf(lines, location),
			Declarations: []declaration{},
		}
		for _, directory := range directories {
			added.Declarations = append(added.Declarations, declaration{Directory: directory, Name: installed[1]})
		}
		if trace, found := reached[location]; found && collected.result.Traces[trace].Previous >= 0 {
			added.Traces = []int{trace}
		}
		collected.add(added)
	}
	return nil
}
