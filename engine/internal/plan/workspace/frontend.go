package workspace

import (
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	markupSuffixes   = map[string]bool{"html": true, "htm": true, "vue": true, "svelte": true, "astro": true}
	jinjaHTMLFile    = regexp.MustCompile(`(?i)\.html?\.(?:jinja|jinja2|j2)$`)
	frontendJSX      = regexp.MustCompile(`(?i)\.[jt]sx$`)
	frontendPackages = map[string]bool{
		"react": true, "react-dom": true, "react-native": true, "preact": true, "vue": true, "nuxt": true, "svelte": true,
		"@sveltejs/kit": true, "@angular/core": true, "solid-js": true, "next": true, "astro": true,
		"@remix-run/react": true, "lit": true,
	}
	dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}
	// Generated reports and build output, excluded at any depth.
	generatedFolders = map[string]bool{
		"coverage": true, "htmlcov": true, "_build": true, "storybook-static": true, "playwright-report": true,
		"test-results": true, ".svelte-kit": true,
	}
	// These also name source folders, so they count only at the root.
	rootGeneratedFolders = map[string]bool{"site": true, "out": true}
)

// nodeExtension is path.extname: "" for a dotfile such as `.html`.
func nodeExtension(file string) string {
	base := filepath.Base(file)
	index := strings.LastIndex(base, ".")
	if index <= 0 {
		return ""
	}
	return base[index:]
}

// isMarkupFile tells whether the accessibility markup scan reads the file.
func isMarkupFile(file string) bool {
	return markupSuffixes[strings.ToLower(strings.TrimPrefix(nodeExtension(file), "."))] || jinjaHTMLFile.MatchString(file)
}

// isPerfMarkupFile is true for Vue and Svelte components, any index.html and SvelteKit's src/app.html.
func isPerfMarkupFile(file string) bool {
	extension := strings.ToLower(nodeExtension(file))
	if extension == ".vue" || extension == ".svelte" {
		return true
	}
	name := strings.ToLower(filepath.Base(file))
	return name == "index.html" || name == "app.html" && filepath.Base(filepath.Dir(file)) == "src"
}

// isGeneratedPath is true for a relative POSIX path inside a generated or report folder.
func isGeneratedPath(relativePath string, subtree bool) bool {
	segments := strings.Split(relativePath, "/")
	folders := segments
	if !subtree {
		folders = segments[:len(segments)-1]
	}
	if len(folders) > 0 && rootGeneratedFolders[folders[0]] {
		return true
	}
	return slices.ContainsFunc(folders, func(segment string) bool { return generatedFolders[segment] })
}

func mayDependOnFrontendPackage(manifestFile string) bool {
	data, err := observed.ReadFile(manifestFile)
	if err != nil {
		// Unreadable dependencies cannot establish that accessibility is inapplicable.
		return true
	}
	var manifest any
	if json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\uFEFF")), &manifest) != nil {
		return true
	}
	object, isObject := manifest.(map[string]any)
	if !isObject {
		return true
	}
	for _, field := range dependencyFields {
		dependencies, isObject := object[field].(map[string]any)
		if !isObject {
			continue
		}
		for name := range dependencies {
			if frontendPackages[name] {
				return true
			}
		}
	}
	return false
}

func isFrontendCandidate(root string, file string) bool {
	return frontendJSX.MatchString(file) || isMarkupFile(file) ||
		path.Base(file) == "package.json" && mayDependOnFrontendPackage(joinPath(root, file))
}

// frontendCandidates is listFrontendCandidateFiles: one inventory per root, shared by detection and the markup pass.
func (p *planner) frontendCandidates(root string) Listing {
	resolved := resolveFrom(p.cwd, root)
	known, ok := p.frontendListings[resolved]
	if !ok {
		listing, err := p.lister.List(ListRequest{Dir: resolved, Exclude: []string{}, IsIgnored: isGeneratedPath, CollectSkipped: true})
		known = frontendListing{listing: listing, noted: map[*[]string]bool{}}
		if err != nil {
			known.err = err.Error()
		}
		// The source checkers report no unreadable folder in a changed-lines scan either.
		if p.options.IsChanged != nil || p.options.Flags.Staged || p.options.Flags.ChangedSince != nil {
			known.listing.SkippedFiles, known.listing.Notes = nil, nil
		}
		p.frontendListings[resolved] = known
	}
	if known.err != "" {
		throw(known.err)
	}
	if !known.noted[p.notes] {
		known.noted[p.notes] = true
		for _, line := range known.listing.Notes {
			p.note(line)
		}
	}
	return known.listing
}

// noteUnreadableFolders names the folders a skipped checker could not look for a config or sources in, for a run whose
// other checkers do not list them.
func (p *planner) noteUnreadableFolders(directory string) {
	if message, failed := thrownMessage(func() { p.frontendCandidates(directory) }); failed {
		p.note(terminalSafe("Note: could not list " + directory + ": " + message))
	}
}

func (p *planner) mayHavePerfMarkup(root string) bool {
	found := true
	caught(func() {
		listing := p.frontendCandidates(root)
		resolved := resolveFrom(p.cwd, root)
		found = len(listing.SkippedFiles) > 0 || slices.ContainsFunc(listing.Files, func(file string) bool {
			absolute := resolveFrom(resolved, file)
			// A markup-only check needs a file that survives the same filters as markupFiles.
			return isPerfMarkupFile(absolute) && !sharedmisc.IsVendoredMinified(file) &&
				(p.options.IsScanned == nil || p.options.IsScanned(absolute))
		})
	})
	return found
}

// hasFrontendSources is whether the folder has JSX, HTML, Vue or Svelte files, a frontend dependency or, failing
// those, a script that holds JSX or imports React.
func (p *planner) hasFrontendSources(directory string) bool {
	resolved := resolveFrom(p.cwd, directory)
	listing := p.frontendCandidates(resolved)
	return len(listing.SkippedFiles) > 0 ||
		slices.ContainsFunc(listing.Files, func(file string) bool { return isFrontendCandidate(resolved, file) }) ||
		p.holdsComponentScripts(resolved, listing.Files)
}

// probeFrontend is the parent's probe; it lists the same files the child's inventory does, but stops at the first
// frontend file, so it notes only the unreadable folders it met before that.
func (p *planner) probeFrontend(root string) bool {
	resolved := resolveFrom(p.cwd, root)
	notes := p.notes
	p.notes = nil
	found := p.hasFrontendSources(resolved)
	p.notes = notes
	prober, probes := p.lister.(Prober)
	if probes && len(p.frontendListings[resolved].listing.Notes) > 0 && !p.probed[resolved] {
		p.probed[resolved] = true
		request := ListRequest{Dir: resolved, IsIgnored: isGeneratedPath}
		for _, line := range prober.ProbeNotes(request, func(file string) bool { return isFrontendCandidate(resolved, file) }) {
			p.note(line)
		}
	}
	return found
}

func (p *planner) hasFrontendSourcesInWorkspaces(directory string, selectors []string) bool {
	if len(selectors) == 0 {
		return p.probeFrontend(directory)
	}
	found := true
	// An unmatched selector is reported by the checker itself.
	caught(func() {
		list := p.discoverWorkspaces(directory, selectors)
		found = slices.ContainsFunc(list.packages, func(workspace Package) bool {
			return p.probeFrontend(workspace.Directory.Directory)
		}) || slices.ContainsFunc(list.withoutConfig, func(workspace Directory) bool {
			return p.probeFrontend(workspace.Directory)
		})
	})
	return found
}

// MarkupPayload is the payload of the engine's "markup" scan.
type MarkupPayload struct {
	Mode         string            `json:"mode"`
	Files        []string          `json:"files"`
	AstroSources map[string]string `json:"astroSources"`
	AstroErrors  map[string]string `json:"astroErrors"`
	// Skipped are the files the listings left out, and Notes the lines their failures print; neither is sent.
	Skipped []SkippedFile `json:"-"`
	Notes   []string      `json:"-"`
	// Explicit marks files named on the command line, which the config's "ignore" does not drop.
	Explicit bool `json:"-"`
}

// markupFiles is planMarkupFiles of markup-files.ts for the folders of a markup scan, as absolute native paths.
// incomplete is set when a listing skipped files or failed.
func (p *planner) markupFiles(roots []string, accepts func(string) bool, checker string, payload *MarkupPayload) []string {
	seen := map[string]bool{}
	files := []string{}
	for _, root := range roots {
		var listing Listing
		if message, failed := thrownMessage(func() { listing = p.frontendCandidates(root) }); failed {
			p.skipMarkupRoot(payload, root, checker, "Could not list markup files: "+message)
			continue
		}
		for _, skipped := range listing.SkippedFiles {
			payload.Skipped = append(payload.Skipped, SkippedFile{File: system.RelativePosix(p.cwd, skipped.File), Reason: skipped.Reason})
		}
		for _, file := range listing.Files {
			absolute := resolveFrom(root, file)
			if !accepts(absolute) || sharedmisc.IsVendoredMinified(file) || p.options.IsScanned != nil && !p.options.IsScanned(absolute) {
				continue
			}
			if !seen[absolute] {
				seen[absolute] = true
				files = append(files, absolute)
			}
		}
	}
	return files
}

// skipMarkupRoot is recordSkippedFile of listedMarkupFiles for a root that cannot be listed.
func (p *planner) skipMarkupRoot(payload *MarkupPayload, root, checker, reason string) {
	file := system.RelativePosix(p.cwd, root)
	if file == "" {
		file = "."
	}
	skipped := SkippedFile{File: file, Reason: reason}
	if !slices.Contains(payload.Skipped, skipped) {
		payload.Skipped = append(payload.Skipped, skipped)
		payload.Notes = append(payload.Notes, system.TerminalSafe("Note: The "+checker+" analysis of "+file+" was incomplete ("+reason+")."))
	}
}

// markupRoots are the folders markupScan of cli-markup.ts lists: the selected packages, or the project folder.
func (p *planner) markupRoots(workspace *Workspace) []string {
	if workspace != nil && len(p.options.Workspaces) > 0 {
		roots := []string{}
		for _, workspacePackage := range workspace.Packages {
			roots = append(roots, resolveFrom(p.cwd, workspacePackage.Directory))
		}
		return roots
	}
	project := resolveFrom(p.cwd, p.options.Project)
	if p.fs.isDirectory(project) {
		return []string{project}
	}
	return []string{filepath.Dir(project)}
}

// markupPayload builds the payload the source child sends, or nil when it lists no file and skips none.
func (p *planner) markupPayload(mode string, workspace *Workspace, accepts func(string) bool) *MarkupPayload {
	payload := &MarkupPayload{Mode: mode, Files: []string{}, AstroSources: map[string]string{}, AstroErrors: map[string]string{}}
	checker := map[string]string{"perf": "performance", "a11y": "accessibility"}[mode]
	files := p.markupFiles(p.markupRoots(workspace), accepts, checker, payload)
	if len(files) == 0 && len(payload.Skipped) == 0 {
		return nil
	}
	for _, absolute := range files {
		file := filepath.ToSlash(absolute)
		payload.Files = append(payload.Files, file)
		if strings.ToLower(nodeExtension(file)) != ".astro" {
			continue
		}
		text, err := system.ReadComponentSource(observed.FS(), absolute, "Astro")
		if err != nil {
			payload.AstroErrors[file] = err.Error()
			continue
		}
		payload.AstroSources[file] = text
	}
	return payload
}
