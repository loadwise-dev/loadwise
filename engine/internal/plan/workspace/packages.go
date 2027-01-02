package workspace

import (
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Directory is a workspace package folder and its manifest name (WorkspaceDirectory).
type Directory struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
}

// Package is a workspace package with its own tsconfig.json or jsconfig.json (WorkspacePackage).
type Package struct {
	Directory
	Config string `json:"config"`
}

type workspaceList struct {
	packages      []Package
	withoutConfig []Directory
	boundaries    map[string]bool
}

// resolvePath is WorkspacePath of workspaces.ts; false is undefined.
type resolvePath func(filename string) (string, bool)

func declaredPath(filename string) (string, bool) { return filename, true }

var projectConfigNames = []string{"tsconfig.json", "jsconfig.json"}

func (p *planner) projectConfig(directory string, resolve resolvePath) string {
	if resolve == nil {
		resolve = declaredPath
	}
	for _, name := range projectConfigNames {
		candidate := joinPath(directory, name)
		if resolved, ok := resolve(candidate); ok && p.fs.isFile(resolved) {
			return candidate
		}
	}
	return ""
}

func (p *planner) defaultResolve(root string) resolvePath {
	return containedPath(p.workspaceBoundary(root))
}

func containedPath(withinBoundary func(string) bool) resolvePath {
	return func(filename string) (string, bool) { return filename, withinBoundary(filename) }
}

// workspaceBoundary is lib/shared/workspace-selection.ts workspaceBoundary.
func (p *planner) workspaceBoundary(root string) func(string) bool {
	if known, ok := p.boundaries[root]; ok {
		return known
	}
	canonicalRoot := p.fs.realTarget(root, 0)
	results := map[string]bool{}
	boundary := func(filename string) bool {
		if previous, ok := results[filename]; ok {
			return previous
		}
		contained := false
		caught(func() { contained = insideOrEqual(canonicalRoot, p.fs.realTarget(filename, 0)) })
		results[filename] = contained
		return contained
	}
	p.boundaries[root] = boundary
	return boundary
}

func (p *planner) workspacePatterns(root string, resolve resolvePath) []string {
	if resolve == nil {
		resolve = p.defaultResolve(root)
	}
	manifestFile := joinPath(root, "package.json")
	var manifest map[string]any
	if resolved, ok := resolve(manifestFile); ok {
		manifest = p.fs.readJSON(resolved)
	}
	if declared, found := manifest["workspaces"]; found {
		var fromManifest any
		switch value := declared.(type) {
		case []any:
			fromManifest = value
		case map[string]any:
			fromManifest = value["packages"]
		}
		return patternList(fromManifest, "workspaces", manifestFile)
	}
	pnpmFile := joinPath(root, "pnpm-workspace.yaml")
	if resolved, ok := resolve(pnpmFile); ok {
		if text, found := readText(resolved); found {
			return pnpmPatterns(text, pnpmFile)
		}
	}
	lernaFile := joinPath(root, "lerna.json")
	var lerna map[string]any
	if resolved, ok := resolve(lernaFile); ok {
		lerna = p.fs.readJSON(resolved)
	}
	if !hasField(lerna, "packages") {
		return nil
	}
	return patternList(lerna["packages"], "packages", lernaFile)
}

// workspaceGlobStat: a recursive glob can match an inaccessible directory before it lists its children.
func (p *planner) workspaceGlobStat(filename string, resolve resolvePath) (isFile bool, isDirectory bool) {
	resolved, ok := resolve(filename)
	if !ok {
		return false, false
	}
	info, err := p.fs.stat(resolved)
	if err != nil {
		return false, false
	}
	return info.Mode().IsRegular(), info.IsDir()
}

func (p *planner) subdirectories(directory string, ok bool) []string {
	if !ok {
		return nil
	}
	names := []string{}
	for _, entry := range p.fs.readChildDirectory(directory) {
		if entry.IsDir() && entry.Name() != "node_modules" && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	return names
}

type segmentSearch struct {
	matches map[string]bool
	target  string
	resolve resolvePath
	visited map[string]bool
}

// matchSegments adds the directories under `directory` that match the remaining glob segments; `**` spans zero or
// more levels. A membership query visits only directories on the path to its target.
func (p *planner) matchSegments(directory string, segments []string, search *segmentSearch) {
	if search.target != "" && !insideOrEqual(directory, search.target) {
		return
	}
	// A pattern such as **/*/** can reach the same suffix through several partitions.
	state := strconv.Itoa(len(segments)) + ":" + directory
	if search.visited[state] {
		return
	}
	search.visited[state] = true
	if len(segments) == 0 {
		if search.target == "" || relative(directory, search.target) == "" {
			search.matches[directory] = true
		}
		return
	}
	segment, rest := segments[0], segments[1:]
	if segment == "**" {
		p.matchSegments(directory, rest, search)
		if search.target != "" && relative(directory, search.target) == "" {
			return
		}
		for _, name := range p.subdirectories(search.resolve(directory)) {
			p.matchSegments(joinPath(directory, name), segments, search)
		}
		return
	}
	if !strings.ContainsAny(segment, "*?{") {
		next := joinPath(directory, segment)
		if _, isDirectory := p.workspaceGlobStat(next, search.resolve); isDirectory {
			p.matchSegments(next, rest, search)
		}
		return
	}
	matcher := system.GlobExpression(segment)
	for _, name := range p.subdirectories(search.resolve(directory)) {
		if matcher.Test(name) {
			p.matchSegments(joinPath(directory, name), rest, search)
		}
	}
}

func (p *planner) expandPattern(root string, pattern string, target string, resolve resolvePath) map[string]bool {
	withoutDot := []string{}
	for segment := range strings.SplitSeq(strings.TrimPrefix(system.NormalizeSlashes(pattern), "./"), "/") {
		if segment != "" && segment != "." {
			withoutDot = append(withoutDot, segment)
		}
	}
	segments := []string{}
	for index, segment := range withoutDot {
		if segment != "**" || index == 0 || withoutDot[index-1] != "**" {
			segments = append(segments, segment)
		}
	}
	matches := map[string]bool{}
	for _, segment := range segments {
		if segment == ".." || strings.Contains(segment, "\x00") {
			return matches
		}
	}
	p.matchSegments(root, segments, &segmentSearch{matches: matches, target: target, resolve: resolve, visited: map[string]bool{}})
	return matches
}

// packageDirectories are the folders the patterns select that hold a package.json, sorted.
func (p *planner) packageDirectories(root string, patterns []string, target string, resolve resolvePath) []string {
	return p.collectPackageDirectories(root, patterns, target, resolve, nil)
}

// Keep the final pattern decisions for the fallback scan without walking the globs twice.
func (p *planner) collectPackageDirectories(root string, patterns []string, target string, resolve resolvePath, boundaries map[string]bool) []string {
	if resolve == nil {
		resolve = p.defaultResolve(root)
	}
	// Glob expansion uses disk spelling, while literal segments keep the manifest's casing.
	included := map[string]string{}
	rootKey := fileKey(root)
	for _, pattern := range patterns {
		exclude := strings.HasPrefix(pattern, "!")
		glob := strings.TrimPrefix(pattern, "!")
		for directory := range p.expandPattern(root, glob, target, resolve) {
			key := fileKey(directory)
			if exclude && boundaries != nil && key != rootKey {
				boundaries[key] = false
			}
			if exclude {
				delete(included, key)
			} else if _, known := included[key]; !known {
				included[key] = directory
			}
		}
	}
	delete(included, rootKey)
	directories := []string{}
	for key, directory := range included {
		if isFile, _ := p.workspaceGlobStat(joinPath(directory, "package.json"), resolve); isFile {
			directories = append(directories, directory)
			if boundaries != nil {
				boundaries[key] = true
			}
		}
	}
	sortUTF16(directories)
	return directories
}

// sortUTF16 orders strings as JavaScript's `<` does.
func sortUTF16(values []string) {
	sort.Slice(values, func(left, right int) bool { return compareUTF16(values[left], values[right]) < 0 })
}

func compareUTF16(left string, right string) int {
	if jskit.IsASCII(left) && jskit.IsASCII(right) {
		return strings.Compare(left, right)
	}
	leftUnits, rightUnits := utf16Units(left), utf16Units(right)
	return slices.Compare(leftUnits, rightUnits)
}

func utf16Units(text string) []uint16 {
	units := make([]uint16, 0, len(text))
	for _, character := range text {
		if character >= 0x10000 {
			character -= 0x10000
			units = append(units, uint16(0xD800+(character>>10)), uint16(0xDC00+(character&0x3FF)))
			continue
		}
		units = append(units, uint16(character))
	}
	return units
}

func (p *planner) manifestName(manifest string, root string, directory string) string {
	if name, isString := p.fs.readJSON(manifest)["name"].(string); isString {
		return name
	}
	return relative(root, directory)
}

// memberName is manifestName for a declared package nobody selected by name. A manifest that cannot be read must not stop
// the check of the other packages, so it is noted and then taken for an empty one.
func (p *planner) memberName(manifest string, root string, directory string) (name string) {
	if message, failed := thrownMessage(func() { name = p.manifestName(manifest, root, directory) }); failed {
		p.noteUnreadableManifest(directory, message)
		p.fs.manifests[manifest] = manifestResult{}
		return relative(root, directory)
	}
	return name
}

func (p *planner) noteUnreadableManifest(directory, message string) {
	if p.unreadableManifests[directory] {
		return
	}
	p.unreadableManifests[directory] = true
	p.note(terminalSafe("Note: " + strings.TrimSuffix(message, ".") + "; package imports that need it were not resolved."))
}

func (p *planner) discoverResolvedWorkspaces(root string) workspaceList {
	resolve := p.defaultResolve(root)
	list := workspaceList{}
	patterns := p.workspacePatterns(root, resolve)
	if len(patterns) > 0 {
		list.boundaries = map[string]bool{fileKey(root): true}
	}
	directories := p.collectPackageDirectories(root, patterns, "", resolve, list.boundaries)
	for _, directory := range directories {
		manifest, ok := resolve(joinPath(directory, "package.json"))
		if !ok {
			continue
		}
		name := p.memberName(manifest, root, directory)
		if config := p.projectConfig(directory, resolve); config != "" {
			list.packages = append(list.packages, Package{Directory{name, directory}, config})
		} else {
			list.withoutConfig = append(list.withoutConfig, Directory{name, directory})
		}
	}
	return list
}

const workspaceBoundaryError = "Workspace packages must stay within the configured project."

// SelectedDirectories returns the root-relative POSIX folders of the --workspace packages matching selectors, packages
// with a config first and then those without one, the order the maintainability scan uses.
func SelectedDirectories(root string, selectors []string) ([]string, error) {
	return SelectedDirectoriesFrom(root, root, selectors)
}

// SelectedDirectoriesFrom is SelectedDirectories for a run whose path selectors were typed in caller, which is not
// root: `rel contracts --report-root`.
func SelectedDirectoriesFrom(caller, root string, selectors []string) ([]string, error) {
	if len(selectors) == 0 {
		return nil, nil
	}
	p := newPlanner(caller, Options{Project: root, Workspaces: selectors})
	var folders []string
	err := run(func() {
		list := p.discoverWorkspaces(root, selectors)
		folders = make([]string, 0, len(list.packages)+len(list.withoutConfig))
		for _, pkg := range list.packages {
			folders = append(folders, relativePosix(root, pkg.Directory.Directory))
		}
		for _, pkg := range list.withoutConfig {
			folders = append(folders, relativePosix(root, pkg.Directory))
		}
	})
	if err != nil {
		return nil, err
	}
	return folders, nil
}

// discoverWorkspaces is discoverWorkspaces of workspaces.ts; `caller` is the working directory.
func (p *planner) discoverWorkspaces(root string, selectors []string) workspaceList {
	if len(selectors) == 0 {
		key := root
		if known, ok := p.discovered[key]; ok {
			return known
		}
		list := p.discoverResolvedWorkspaces(root)
		p.discovered[key] = list
		return list
	}
	withinBoundary := p.workspaceBoundary(root)
	resolve := containedPath(withinBoundary)
	requirePath := func(filename string) string {
		if !withinBoundary(filename) {
			throw(workspaceBoundaryError)
		}
		return filename
	}
	requireDeclared := func(filename string) (string, bool) { return requirePath(filename), true }
	boundaries := map[string]bool{fileKey(root): true}
	directories := p.collectPackageDirectories(root, p.workspacePatterns(root, requireDeclared), "", resolve, boundaries)
	readWorkspace := func(directory string) Directory {
		return Directory{p.manifestName(requirePath(joinPath(directory, "package.json")), root, directory), directory}
	}
	list := workspaceList{boundaries: boundaries}
	for _, workspace := range p.scopedWorkspaceDirectories(root, selectors, directories, withinBoundary, readWorkspace) {
		if config := p.projectConfig(workspace.Directory, requireDeclared); config != "" {
			list.packages = append(list.packages, Package{workspace, config})
		} else {
			list.withoutConfig = append(list.withoutConfig, workspace)
		}
	}
	return list
}

var (
	pathSeparator = regexp.MustCompile(`[\\/]`)
	scopedPackage = regexp.MustCompile(`^@[^\\/]+/[^\\/]+$`)
)

func isExplicitPath(selector string) bool {
	if filepath.IsAbs(selector) || strings.HasPrefix(selector, "/") || strings.HasPrefix(selector, "\\") ||
		selector == "." || selector == ".." {
		return true
	}
	return pathSeparator.MatchString(selector) && !scopedPackage.MatchString(selector)
}

// scopedWorkspaceDirectories is lib/shared/workspace-selection.ts scopedWorkspaceDirectories.
func (p *planner) scopedWorkspaceDirectories(
	root string,
	selectors []string,
	candidates []string,
	withinBoundary func(string) bool,
	readWorkspace func(string) Directory,
) []Directory {
	canonicalRoot := p.fs.realTarget(root, 0)
	selected := map[string]Directory{}
	var names []Directory
	namesLoaded := false
	namedWorkspaces := func() []Directory {
		if !namesLoaded {
			for _, candidate := range candidates {
				// Unreadable or malformed manifests cannot identify a workspace by name.
				caught(func() { names = append(names, readWorkspace(candidate)) })
			}
			namesLoaded = true
		}
		return names
	}
	for _, selector := range selectors {
		if jskit.Trim(selector) == "" {
			throw("--workspace needs a name.")
		}
		paths := []string{resolveFrom(p.cwd, selector)}
		if byRoot := resolveFrom(root, selector); byRoot != paths[0] {
			paths = append(paths, byRoot)
		}
		localPaths := []string{}
		for _, candidate := range paths {
			if insideOrEqual(root, candidate) || insideOrEqual(canonicalRoot, candidate) {
				localPaths = append(localPaths, candidate)
			}
		}
		containedPaths := []string{}
		for _, candidate := range localPaths {
			if withinBoundary(candidate) {
				containedPaths = append(containedPaths, candidate)
			}
		}
		leavesProject := len(localPaths) == 0 || len(containedPaths) != len(localPaths)
		explicitPath := isExplicitPath(selector)
		if explicitPath && leavesProject {
			throw(workspaceBoundaryError)
		}
		requested := map[string]bool{}
		for _, candidate := range containedPaths {
			requested[p.fs.realTarget(candidate, 0)] = true
		}
		matches := []Directory{}
		for _, candidate := range candidates {
			if requested[p.fs.realTarget(candidate, 0)] {
				matches = append(matches, readWorkspace(candidate))
			}
		}
		if !explicitPath {
			matches = p.addNamedMatches(matches, namedWorkspaces(), selector)
		}
		if len(matches) == 0 {
			if leavesProject {
				throw(workspaceBoundaryError)
			}
			throw(unmatchedWorkspaceMessage(selector, namedWorkspaces()))
		}
		for _, workspace := range matches {
			selected[workspace.Directory] = workspace
		}
	}
	result := []Directory{}
	for _, candidate := range candidates {
		if workspace, ok := selected[candidate]; ok {
			result = append(result, workspace)
		}
	}
	return result
}

// addNamedMatches adds the packages a selector names; an unscoped name counts only when nothing else matched.
func (p *planner) addNamedMatches(matches, workspaces []Directory, selector string) []Directory {
	for _, workspace := range workspaces {
		if workspace.Name == selector {
			matches = append(matches, workspace)
		}
	}
	if len(matches) == 0 {
		return p.matchUnscopedName(workspaces, selector)
	}
	return matches
}

// matchUnscopedName lets `web` select `@org/web` when it is the only package with that unscoped name.
func (p *planner) matchUnscopedName(workspaces []Directory, selector string) []Directory {
	matches := []Directory{}
	for _, workspace := range workspaces {
		if strings.HasPrefix(workspace.Name, "@") && workspace.Name[strings.Index(workspace.Name, "/")+1:] == selector {
			matches = append(matches, workspace)
		}
	}
	if len(matches) < 2 {
		return matches
	}
	// Keep all declared paths when they point to the same package.
	target := p.fs.realTarget(matches[0].Directory, 0)
	for _, match := range matches[1:] {
		if p.fs.realTarget(match.Directory, 0) != target {
			return nil
		}
	}
	return matches
}

const maxListedNames = 10

func unmatchedWorkspaceMessage(selector string, workspaces []Directory) string {
	base := "--workspace " + selector + " matches no workspace package."
	seen := map[string]bool{}
	names := []string{}
	for _, workspace := range workspaces {
		if workspace.Name != "" && !seen[workspace.Name] {
			seen[workspace.Name] = true
			names = append(names, workspace.Name)
		}
	}
	if len(names) == 0 {
		return base
	}
	sortLocale(names)
	shown := strings.Join(names[:min(len(names), maxListedNames)], ", ")
	if remaining := len(names) - maxListedNames; remaining > 0 {
		shown += " and " + strconv.Itoa(remaining) + " more"
	}
	return base + " Available: " + shown + "." + didYouMean(selector, names)
}

func didYouMean(input string, candidates []string) string {
	typed := strings.ToLower(input)
	allowed := min(3, max(1, len(utf16Units(typed))/3))
	best, bestDistance := "", allowed+1
	for _, candidate := range candidates {
		normalized := strings.ToLower(candidate)
		if typed == normalized {
			best = candidate
			break
		}
		typedUnits, candidateUnits := utf16Units(typed), utf16Units(normalized)
		if abs(len(typedUnits)-len(candidateUnits)) >= bestDistance {
			continue
		}
		if distance := editDistance(typedUnits, candidateUnits); distance < bestDistance {
			best, bestDistance = candidate, distance
		}
	}
	if best == "" {
		return ""
	}
	return ` Did you mean "` + best + `"?`
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func editDistance(first []uint16, second []uint16) int {
	var beforePrevious []int
	previous := make([]int, len(second)+1)
	for index := range previous {
		previous[index] = index
	}
	for row := 1; row <= len(first); row++ {
		current := []int{row}
		for column := 1; column <= len(second); column++ {
			substitution := previous[column-1]
			if first[row-1] != second[column-1] {
				substitution++
			}
			best := min(previous[column]+1, current[column-1]+1, substitution)
			if row > 1 && column > 1 && first[row-1] == second[column-2] && first[row-2] == second[column-1] {
				best = min(best, beforePrevious[column-2]+1)
			}
			current = append(current, best)
		}
		beforePrevious, previous = previous, current
	}
	return previous[len(second)]
}

// workspacePackagesAround is the ordered [name, directory] pairs of the monorepo around `directory`: the
// `workspacePackages` of each program job. A name declared twice keeps its first position and its last directory,
// as a JavaScript Map does.
func (p *planner) workspacePackagesAround(directory string) [][2]string {
	packages, _ := p.packagesAround(directory)
	return packages
}

// packagesAround also returns the identity of the Map Node builds: the monorepo root, or the folder itself for the fresh
// empty Map a folder outside any monorepo gets.
func (p *planner) packagesAround(directory string) ([][2]string, string) {
	directory = filepath.Clean(directory)
	if root, ok := p.rootByDirectory[directory]; ok {
		if root == "" {
			return [][2]string{}, "\x00" + directory
		}
		return p.packagesByRoot[root], root
	}
	packages, root := p.findPackagesAround(directory)
	p.rootByDirectory[directory] = root
	if root == "" {
		return packages, "\x00" + directory
	}
	return packages, root
}

func (p *planner) findPackagesAround(directory string) ([][2]string, string) {
	for current := directory; ; current = filepath.Dir(current) {
		if p.fs.isTempRoot(current) {
			return [][2]string{}, ""
		}
		var patterns []string
		if p.fs.isFile(joinPath(current, "package.json")) || p.fs.isFile(joinPath(current, "pnpm-workspace.yaml")) ||
			p.fs.isFile(joinPath(current, "lerna.json")) {
			patterns = p.namingPatterns(current)
		}
		if len(patterns) > 0 {
			packages, ok := p.packagesByRoot[current]
			if !ok {
				packages = p.packagesByName(current, patterns)
				p.packagesByRoot[current] = packages
			}
			return packages, current
		}
		if filepath.Dir(current) == current {
			return [][2]string{}, ""
		}
	}
}

// namingPatterns are the workspace patterns of a folder around a scanned config. They only name packages for imports, so
// a manifest that cannot be read is noted, unless it is the scanned folder's own.
func (p *planner) namingPatterns(directory string) (patterns []string) {
	message, failed := thrownMessage(func() { patterns = p.workspacePatterns(directory, nil) })
	if !failed {
		return patterns
	}
	if directory == p.scannedFolder() {
		throw(message)
	}
	p.noteUnreadableManifest(directory, message)
	return nil
}

func (p *planner) scannedFolder() string {
	project := resolveFrom(p.cwd, p.options.Project)
	if p.fs.isFile(project) {
		return filepath.Dir(project)
	}
	return project
}

func (p *planner) packagesByName(root string, patterns []string) [][2]string {
	resolve := p.defaultResolve(root)
	packages := [][2]string{}
	positions := map[string]int{}
	for _, directory := range p.packageDirectories(root, patterns, "", resolve) {
		// A sibling with an unreadable manifest cannot resolve an import by package name.
		caught(func() {
			manifest, ok := resolve(joinPath(directory, "package.json"))
			if !ok {
				return
			}
			name, isString := p.fs.readJSON(manifest)["name"].(string)
			if !isString {
				return
			}
			if position, known := positions[name]; known {
				packages[position][1] = directory
				return
			}
			positions[name] = len(packages)
			packages = append(packages, [2]string{name, directory})
		})
	}
	return packages
}
