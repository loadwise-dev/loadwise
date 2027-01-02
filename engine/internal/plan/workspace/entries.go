package workspace

import (
	"path/filepath"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
)

// ScanEntry is one config to scan (source-inputs.ts ScanEntry): Scope is the folder whose files it reports, "" for
// every file it includes; Companion marks a jsconfig that only adds files.
type ScanEntry struct {
	Config    string
	Scope     string
	Companion bool
	Explicit  bool
	// Named marks a config file the user gave as the project, whose own faults stop the scan.
	Named         bool
	ExcludedRoots map[string]bool
}

// resolveConfig is source-inputs.ts resolveConfig.
func (p *planner) resolveConfig(input string) string {
	absolute := resolveFrom(p.cwd, input)
	info := p.fs.statIfPresent(absolute)
	if info != nil && info.Mode().IsRegular() {
		return absolute
	}
	if info == nil || !info.IsDir() {
		throw("Project config does not exist: " + input)
	}
	for _, name := range projectConfigNames {
		if candidate := joinPath(absolute, name); p.fs.isFile(candidate) {
			return candidate
		}
	}
	if ancestor := p.coveringConfig(absolute); ancestor != "" {
		return ancestor
	}
	throw("No tsconfig.json or jsconfig.json in " + input + ". Pass source files explicitly.")
	return ""
}

func (p *planner) companionOf(config string) string {
	jsconfig := joinPath(filepath.Dir(config), "jsconfig.json")
	if filepath.Base(config) == "tsconfig.json" && p.fs.exists(jsconfig) {
		return jsconfig
	}
	return ""
}

// projectConfigs are the configs of one `-p` input, each reporting the input folder or the config's own folder.
func (p *planner) projectConfigs(input string) []ScanEntry {
	config := p.resolveConfig(input)
	isFolder := p.fs.isDirectory(resolveFrom(p.cwd, input))
	scope := filepath.Dir(config)
	if isFolder {
		scope = resolveFrom(p.cwd, input)
	}
	entries := []ScanEntry{{Config: config, Scope: scope, Explicit: !isFolder, Named: !isFolder}}
	if companion := p.companionOf(config); isFolder && companion != "" {
		entries = append(entries, ScanEntry{Config: companion, Scope: scope, Companion: true})
	}
	return entries
}

// folderEntries are a folder input's configs; the root config leaves out what other packages own.
func (p *planner) folderEntries(input string, ownership *Ownership) []ScanEntry {
	entries := p.projectConfigs(input)
	if ownership == nil {
		return entries
	}
	for index := range entries {
		if fileKey(entries[index].Config) == ownership.RootConfig {
			entries[index].ExcludedRoots = ownership.RootExclusions
		}
	}
	return entries
}

func (p *planner) workspaceEntries(configs []string, ownership *Ownership) []ScanEntry {
	entries := []ScanEntry{}
	for _, input := range configs {
		if p.fs.isDirectory(resolveFrom(p.cwd, input)) {
			entries = append(entries, p.folderEntries(input, ownership)...)
			continue
		}
		config := p.resolveConfig(input)
		if ownership != nil {
			if entry, ok := ownership.buildEntries[fileKey(config)]; ok {
				entries = append(entries, entry)
				continue
			}
			// Promoted configs report only their own package's roots. Root jsconfig owns the other inputs.
			if ownedScope := ownership.PromotedScopes[fileKey(config)]; ownedScope != "" {
				entries = append(entries, ScanEntry{Config: config, Scope: ownedScope, Explicit: true})
				continue
			}
		}
		entries = append(entries, ScanEntry{Config: config})
		if companion := p.companionOf(config); companion != "" {
			entries = append(entries, ScanEntry{Config: companion, Companion: true})
		}
	}
	return entries
}

// Program is one program job of the source scan's plan: its config ("" for the standalone sweep) and the
// `workspacePackages` it resolves sibling packages with. Request numbers the engine request that carries it.
type Program struct {
	Config string
	// WorkspacePackages are ordered [name, directory] pairs, as the engine request sends them.
	WorkspacePackages [][2]string
	Request           int
}

var (
	componentFile   = regexp.MustCompile(`(?i)\.(?:vue|svelte)$`)
	scriptBlock     = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	externalScript  = regexp.MustCompile(`(?i)(?:^|\s)src\s*=`)
	scriptLanguage  = regexp.MustCompile(`(?i)(?:^|\s)lang\s*=\s*["']?([\w-]*)`)
	scriptLanguages = map[string]bool{"": true, "js": true, "javascript": true, "ts": true, "typescript": true, "jsx": true, "tsx": true}
)

// hasComponentScript approximates ComponentScripts.add: whether a component has a non-empty script block of its own.
func hasComponentScript(filename string) bool {
	data, err := observed.ReadFile(filename)
	if err != nil {
		return false
	}
	for _, block := range scriptBlock.FindAllStringSubmatch(string(data), -1) {
		attributes := block[1]
		if externalScript.MatchString(attributes) {
			continue
		}
		language := ""
		if match := scriptLanguage.FindStringSubmatch(attributes); match != nil {
			language = strings.ToLower(match[1])
		}
		if scriptLanguages[language] && strings.TrimSpace(block[2]) != "" {
			return true
		}
	}
	return false
}

// programPlanner replays the source scan far enough to tell which configs become program jobs, in which order, and
// which engine request carries each.
type programPlanner struct {
	p           *planner
	configs     map[string]bool
	scanned     map[string]bool
	analyzed    map[string]bool
	pending     []Program
	pendingRoot []string
	programs    []Program
	request     int
}

func (planner *programPlanner) runPending() {
	if len(planner.pending) == 0 {
		return
	}
	for _, file := range planner.pendingRoot {
		planner.scanned[file] = true
	}
	for index := range planner.pending {
		planner.pending[index].Request = planner.request
	}
	planner.programs = append(planner.programs, planner.pending...)
	planner.pending, planner.pendingRoot = nil, nil
	planner.request++
}

func (planner *programPlanner) scan(roots []string, analyzes func(string) bool, config string, packages [][2]string) {
	inputs := []string{}
	for _, root := range roots {
		if componentFile.MatchString(root) {
			key := fileKey(filepath.Clean(root))
			if planner.analyzed[key] || !analyzes(root) {
				continue
			}
			planner.analyzed[key] = true
			if hasComponentScript(root) {
				inputs = append(inputs, key)
			}
			continue
		}
		if isSourceInput(root) && analyzes(root) {
			inputs = append(inputs, fileKey(filepath.Clean(root)))
		}
	}
	if len(inputs) == 0 {
		return
	}
	planner.pending = append(planner.pending, Program{Config: config, WorkspacePackages: packages})
	planner.pendingRoot = append(planner.pendingRoot, inputs...)
}

func (planner *programPlanner) visit(entry ScanEntry) {
	p := planner.p
	canonical := fileKey(p.fs.realDirectory(entry.Config))
	if planner.configs[canonical] {
		return
	}
	planner.configs[canonical] = true
	parsed := p.configs.parseProjectConfig(entry.Config)
	for _, reference := range parsed.references {
		missing := p.fs.statIfPresent(filepath.FromSlash(reference)) == nil
		// The source scan reports a reference that names nothing.
		if missing && (!entry.Named || parsed.broken || tsconfig.IsGenerated(filepath.Dir(entry.Config), reference)) {
			continue
		}
		planner.visit(ScanEntry{Config: p.resolveConfig(reference), Scope: entry.Scope, Explicit: entry.Explicit})
	}
	packages, _ := p.packagesAround(filepath.Dir(entry.Config))
	if p.options.DeferPrograms {
		planner.programs = append(planner.programs, Program{Config: entry.Config, WorkspacePackages: packages})
		return
	}
	isNew := func(filename string) bool {
		return !entry.Companion || !planner.scanned[fileKey(filepath.Clean(filename))]
	}
	rootFiles := []string{}
	for index, file := range parsed.fileNames {
		if index >= parsed.literalCount || p.fs.isFile(filepath.FromSlash(file)) {
			rootFiles = append(rootFiles, file)
		}
	}
	// A companion reports only what the configs before it left unscanned.
	if entry.Companion {
		planner.runPending()
	}
	analyzes := func(filename string) bool {
		return (entry.Scope == "" || insideOrEqual(entry.Scope, filename)) && isNew(filename) &&
			!entry.ExcludedRoots[fileKey(filename)]
	}
	planner.scan(rootFiles, analyzes, entry.Config, packages)
}

// planPrograms lists the program jobs of the source scan: each entry's referenced configs first, then the entry, and
// last the standalone sweep of the configless sources no config scanned.
func (p *planner) planPrograms(entries []ScanEntry, standaloneFiles []string) []Program {
	planner := &programPlanner{p: p, configs: map[string]bool{}, scanned: map[string]bool{}, analyzed: map[string]bool{}}
	configs := make([]string, len(entries))
	for index, entry := range entries {
		configs[index] = entry.Config
	}
	p.configs.prefetchProjects(configs)
	for _, entry := range entries {
		planner.visit(entry)
	}
	common := p.commonWorkspace(entries)
	if p.options.DeferPrograms {
		return planner.programs
	}
	planner.runPending()
	sweep := []string{}
	for _, file := range standaloneFiles {
		if !planner.scanned[fileKey(filepath.Clean(file))] {
			sweep = append(sweep, file)
		}
	}
	planner.scan(sweep, func(string) bool { return true }, "", common)
	planner.runPending()
	return planner.programs
}

// commonWorkspace is the package map every entry shares. Node leaves it undefined when the entries belong to
// different ones, which the engine request sends as an empty list.
func (p *planner) commonWorkspace(entries []ScanEntry) [][2]string {
	if len(entries) == 0 {
		return [][2]string{}
	}
	first, firstIdentity := p.packagesAround(filepath.Dir(entries[0].Config))
	for _, entry := range entries[1:] {
		if _, identity := p.packagesAround(filepath.Dir(entry.Config)); identity != firstIdentity {
			return [][2]string{}
		}
	}
	return first
}
