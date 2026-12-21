package workspace

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

var (
	markupSuffixes   = map[string]bool{"html": true, "htm": true, "vue": true, "svelte": true, "astro": true}
	jinjaHTMLFile    = regexp.MustCompile(`(?i)\.html?\.(?:jinja|jinja2|j2)$`)
	frontendJSX      = regexp.MustCompile(`(?i)\.[jt]sx$`)
	frontendPackages = map[string]bool{
		"react": true, "react-dom": true, "preact": true, "vue": true, "nuxt": true, "svelte": true,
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

// isMarkupFile is lib/accessibility/frontend-detect.ts isMarkupFile.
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
	data, err := os.ReadFile(manifestFile)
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
	if known, ok := p.frontendListings[resolved]; ok {
		if known.err != "" {
			throw(known.err)
		}
		return known.listing
	}
	listing, err := p.lister.List(ListRequest{Dir: resolved, Exclude: []string{}, IsIgnored: isGeneratedPath, CollectSkipped: true})
	result := frontendListing{listing: listing}
	if err != nil {
		result = frontendListing{err: err.Error()}
	}
	p.frontendListings[resolved] = result
	if result.err != "" {
		throw(result.err)
	}
	return listing
}

func (p *planner) mayHavePerfMarkup(root string) bool {
	found := true
	caught(func() {
		listing := p.frontendCandidates(root)
		resolved := resolveFrom(p.cwd, root)
		found = len(listing.SkippedFiles) > 0 || slices.ContainsFunc(listing.Files, func(file string) bool {
			return isPerfMarkupFile(resolveFrom(resolved, file))
		})
	})
	return found
}

// hasFrontendSources is whether the folder has JSX, HTML, Vue or Svelte files or a frontend dependency.
func (p *planner) hasFrontendSources(directory string) bool {
	resolved := resolveFrom(p.cwd, directory)
	listing := p.frontendCandidates(resolved)
	return len(listing.SkippedFiles) > 0 ||
		slices.ContainsFunc(listing.Files, func(file string) bool { return isFrontendCandidate(resolved, file) })
}

// probeFrontend is the parent's probe; it lists the same files the child's inventory does.
func (p *planner) probeFrontend(root string) bool {
	return p.hasFrontendSources(root)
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

// MarkupPayload is the payload of the engine's "markup" scan (lib/accessibility/engine-markup.ts).
type MarkupPayload struct {
	Mode         string            `json:"mode"`
	Files        []string          `json:"files"`
	AstroSources map[string]string `json:"astroSources"`
	AstroErrors  map[string]string `json:"astroErrors"`
}

// markupFiles is planMarkupFiles of markup-files.ts for the folders of a markup scan, as absolute native paths.
// incomplete is set when a listing skipped files or failed.
func (p *planner) markupFiles(roots []string, accepts func(string) bool, incomplete *bool) []string {
	seen := map[string]bool{}
	files := []string{}
	for _, root := range roots {
		var listing Listing
		if caught(func() { listing = p.frontendCandidates(root) }) {
			*incomplete = true
			continue
		}
		if len(listing.SkippedFiles) > 0 {
			*incomplete = true
		}
		for _, file := range listing.Files {
			if sharedmisc.IsVendoredMinified(file) {
				continue
			}
			absolute := resolveFrom(root, file)
			if !accepts(absolute) || p.options.IsScanned != nil && !p.options.IsScanned(absolute) {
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

// markupPayload builds the payload the source child sends, or nil when it lists no file and sends none.
// incomplete is set when a listing skipped files or failed.
func (p *planner) markupPayload(mode string, workspace *Workspace, accepts func(string) bool, incomplete *bool) *MarkupPayload {
	files := p.markupFiles(p.markupRoots(workspace), accepts, incomplete)
	if len(files) == 0 {
		return nil
	}
	payload := &MarkupPayload{Mode: mode, Files: []string{}, AstroSources: map[string]string{}, AstroErrors: map[string]string{}}
	for _, absolute := range files {
		file := filepath.ToSlash(absolute)
		payload.Files = append(payload.Files, file)
		if strings.ToLower(nodeExtension(file)) != ".astro" {
			continue
		}
		text, err := os.ReadFile(absolute)
		if err != nil {
			payload.AstroErrors[file] = err.Error()
			continue
		}
		payload.AstroSources[file] = string(text)
	}
	return payload
}
