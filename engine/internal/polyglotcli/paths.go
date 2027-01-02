package polyglotcli

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// isMissingPathError reports what libuv calls ENOENT or ENOTDIR and Go does not call a missing file.
func isMissingPathError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.ENOTDIR || (runtime.GOOS == "windows" && errno == windowsInvalidName)
}

// diskSpelling is the spelling of an input that two spellings of one file share.
func diskSpelling(input string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		// The default macOS volume ignores case, so a differently cased spelling must not be scanned twice.
		return diskCasedPath(input)
	case "windows":
		// Preserve links and distinct entries in case-sensitive directories.
		actual, err := observed.Realpath(input)
		if err != nil {
			return "", err
		}
		if jskit.ToLowerCase(actual) == jskit.ToLowerCase(input) {
			return actual, nil
		}
	}
	return input, nil
}

// diskCasedPath gives every component of an absolute path its case on disk; a link keeps the name it was given,
// since its target's name is not an entry of its parent folder.
func diskCasedPath(input string) (string, error) {
	current := filepath.VolumeName(input) + string(filepath.Separator)
	for _, segment := range strings.Split(strings.TrimPrefix(input, current), string(filepath.Separator)) {
		if segment == "" {
			continue
		}
		candidate := filepath.Join(current, segment)
		if _, err := observed.Lstat(candidate); err != nil {
			return "", err
		}
		if fixwrite.IsLink(candidate) {
			current = candidate
			continue
		}
		actual, err := observed.Realpath(candidate)
		if err != nil {
			return "", err
		}
		name := filepath.Base(actual)
		if jskit.ToLowerCase(name) != jskit.ToLowerCase(segment) {
			name = segment
		}
		current = filepath.Join(current, name)
	}
	return current, nil
}

func argumentBudget() int {
	if runtime.GOOS == "windows" {
		return 24_000
	}
	return 100_000
}

func argCost(argument string) int {
	if runtime.GOOS == "windows" {
		return jskit.Length(argument) + 1
	}
	return len(argument) + 1
}

func batchInputs(budget int, inputs []string) [][]string {
	var batches [][]string
	var current []string
	used := 0
	for _, input := range inputs {
		cost := argCost(input)
		if len(current) > 0 && used+cost > budget {
			batches = append(batches, current)
			current, used = nil, 0
		}
		current = append(current, input)
		used += cost
	}
	if len(current) > 0 {
		batches = append(batches, current)
	}
	return batches
}

type filtered struct {
	inputs
	// directoryGlobs holds, for a folder with exclusions, the exclusion globs of each process that scans it.
	directoryGlobs map[string][][]string
}

// walked is what a folder holds: the files to scan (or the folder itself when nothing below it is excluded) and the
// excluded files and folders.
type walked struct{ items, excluded []string }

func collectNonIgnored(request ScanRequest, directory string) (walked, error) {
	entries, err := observed.ReadDir(directory)
	if err != nil {
		return walked{}, err
	}
	var found walked
	for _, entry := range entries {
		full := request.Env.Path.Join(directory, entry.Name())
		if entry.IsDir() {
			if excludedDirectoryNames[entry.Name()] {
				continue
			}
			if request.IsIgnored(full, true) {
				found.excluded = append(found.excluded, full)
				continue
			}
			nested, err := collectNonIgnored(request, full)
			if err != nil {
				return walked{}, err
			}
			found.items = append(found.items, nested.items...)
			found.excluded = append(found.excluded, nested.excluded...)
			continue
		}
		if !entry.Type().IsRegular() ||
			!slices.Contains(request.Extensions, jskit.ToLowerCase(jskit.NodeExtname(entry.Name()))) {
			continue
		}
		if request.IsIgnored(full, false) {
			found.excluded = append(found.excluded, full)
			continue
		}
		found.items = append(found.items, full)
	}
	if len(found.excluded) == 0 && len(found.items) > 0 {
		return walked{items: []string{directory}}, nil
	}
	if len(found.items) == 0 && len(found.excluded) > 0 {
		return walked{excluded: []string{directory}}, nil
	}
	return found, nil
}

func applyIgnoreFilter(request ScanRequest, resolved inputs, budget int) (filtered, error) {
	result := filtered{inputs: resolved, directoryGlobs: map[string][][]string{}}
	if request.IsIgnored == nil {
		return result, nil
	}
	result.inputs = inputs{}
	for _, input := range resolved.paths {
		if slices.Contains(resolved.explicit, input) {
			if !request.IsIgnored(input, false) {
				result.paths = append(result.paths, input)
				result.explicit = append(result.explicit, input)
			}
			continue
		}
		if request.IsIgnored(input, true) {
			continue
		}
		found, err := collectNonIgnored(request, input)
		if err != nil {
			return filtered{}, err
		}
		if len(found.excluded) == 0 {
			result.paths = append(result.paths, input)
			continue
		}
		if len(found.items) == 0 {
			continue
		}
		result.paths = append(result.paths, input)
		relative := func(files []string) []string {
			names := make([]string, len(files))
			for index, file := range files {
				names[index] = system.ToPosixPath(request.Env.Path.Relative(request.Env.Cwd, input, file))
			}
			return names
		}
		result.directoryGlobs[input] = exclusionBatches(input, relative(found.items), relative(found.excluded), budget)
	}
	return result, nil
}

func excludeLiteral(relative string) string {
	var glob strings.Builder
	glob.WriteString("--globs=!/")
	for _, character := range relative {
		if strings.ContainsRune(`\*?[]{}`, character) {
			glob.WriteByte('\\')
		}
		glob.WriteRune(character)
	}
	return glob.String()
}

type siblingGroup struct {
	glob    string
	members []string
}

// prefixGroups splits at the first differing character. A shorter name that ends there needs an exact exclusion,
// since a wildcard would also hide its longer siblings.
func prefixGroups(names []string) []siblingGroup {
	shared := 0
	for _, character := range names[0] {
		next := shared + len(string(character))
		if slices.ContainsFunc(names, func(name string) bool {
			return len(name) < next || name[shared:next] != string(character)
		}) {
			break
		}
		shared = next
	}
	var groups []siblingGroup
	indexOf := map[string]int{}
	for _, name := range names {
		rest, next := name[shared:], ""
		for _, character := range rest {
			next = string(character)
			break
		}
		glob := excludeLiteral(name[:shared] + next)
		if next != "" {
			glob += "*"
		}
		index, found := indexOf[glob]
		if !found {
			index, indexOf[glob] = len(groups), len(groups)
			groups = append(groups, siblingGroup{glob: glob})
		}
		groups[index].members = append(groups[index].members, name)
	}
	return groups
}

// exclusionBatches: passing retained files explicitly would bypass .gitignore and .ignore, so the folder stays the
// input and, for a long exclusion list, each half excludes the other's sibling prefixes. nil when no split fits.
func exclusionBatches(directory string, items, excluded []string, budget int) [][]string {
	ignored := map[string]bool{}
	var unique []string
	for _, name := range excluded {
		if !ignored[name] {
			ignored[name] = true
			unique = append(unique, name)
		}
	}
	var batches [][]string
	var partition func(outside, names []string) bool
	partition = func(outside, names []string) bool {
		omitted := unique
		if names != nil {
			omitted = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !ignored[name] })
			if len(omitted) == len(names) {
				return true
			}
		}
		arguments := slices.Clone(outside)
		used := argCost(directory)
		for _, glob := range outside {
			used += argCost(glob)
		}
		if used > budget {
			return false
		}
		for _, name := range omitted {
			glob := excludeLiteral(name)
			used += argCost(glob)
			if used > budget {
				break
			}
			arguments = append(arguments, glob)
		}
		if used <= budget {
			batches = append(batches, arguments)
			return true
		}
		if names == nil {
			names = append(slices.Clone(unique), items...)
		}
		groups := prefixGroups(names)
		if len(groups) < 2 {
			return false
		}
		left, right := groups[:len(groups)/2], groups[len(groups)/2:]
		for _, half := range [2][2][]siblingGroup{{left, right}, {right, left}} {
			guards := slices.Clone(outside)
			for _, sibling := range half[1] {
				guards = append(guards, sibling.glob)
			}
			members := []string{}
			for _, group := range half[0] {
				members = append(members, group.members...)
			}
			if !partition(guards, members) {
				return false
			}
		}
		return true
	}
	if !partition(nil, nil) {
		return nil
	}
	return batches
}
