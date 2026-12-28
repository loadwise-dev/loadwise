package analysismodule

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const componentKitReason = "This file is in the component kit folder that components.json names, where exports nothing imports yet are expected."

const defaultKitFolder = "components/ui"

// componentKitFolders is where shadcn writes the components of each package with a components.json.
func componentKitFolders(project scannedProject, inventory []string) []string {
	folders := []string{}
	for _, file := range inventory {
		if nodepath.Posix.Basename(file) != "components.json" {
			continue
		}
		aliases, isObject := asJSONObject(valueOf(project.readConfig(file), "aliases"))
		if !isObject {
			continue
		}
		alias, _ := valueOf(aliases, "ui").(string)
		if components, _ := valueOf(aliases, "components").(string); alias == "" && components != "" {
			alias = defaultKitAlias(components)
		}
		directory := nodepath.Posix.Dirname(file)
		for _, folder := range project.kitAliasFolders(directory, alias) {
			folders = append(folders, nodepath.Posix.Join(directory, folder))
		}
	}
	return folders
}

// defaultKitAlias is where the CLI writes without a `ui` alias. A components alias that already ends in `components/ui`
// names the folder of the kit itself; a folder such as `@/ui` can hold the components of the project too.
func defaultKitAlias(components string) string {
	if strings.HasSuffix(components, "/"+defaultKitFolder) {
		return components
	}
	return components + "/ui"
}

// kitAliasFolders reads an alias through the subpath imports of package.json, such as `#comp/*`, before guessing. Like
// Node, it takes the longest key that fits.
func (project scannedProject) kitAliasFolders(directory, alias string) []string {
	if !strings.HasPrefix(alias, "#") {
		return kitFolderCandidates(alias)
	}
	manifest := project.readConfig(nodepath.Posix.Join(directory, "package.json"))
	imports, isObject := asJSONObject(valueOf(manifest, "imports"))
	if !isObject {
		return kitFolderCandidates(alias)
	}
	longest, folder := -1, ""
	for key := range imports.Keys() {
		prefix, isPattern := strings.CutSuffix(key, "*")
		rest, matched := strings.CutPrefix(alias, prefix)
		target, _ := valueOf(imports, key).(string)
		if isPattern && matched && len(prefix) > longest && strings.Contains(target, "*") {
			longest, folder = len(prefix), strings.Replace(target, "*", rest, 1)
		}
	}
	if folder != "" {
		return []string{folder}
	}
	return kitFolderCandidates(alias)
}

// kitFolderCandidates reads an alias such as `@/components/ui`, `~/components/ui` or `$lib/components/ui` as the
// package folders it can stand for: the alias root is the package or its src.
func kitFolderCandidates(alias string) []string {
	if alias == "" {
		alias = "@/" + defaultKitFolder
	}
	first, rest, nested := strings.Cut(alias, "/")
	switch {
	case !nested:
		return nil
	case first == "$lib":
		return []string{"src/lib/" + rest}
	case first == "@" || first == "~" || first == "#" || first == ".":
		return []string{rest, "src/" + rest, "app/" + rest}
	case strings.HasPrefix(first, "@"):
		// A workspace package name; that package has its own components.json.
		return nil
	}
	return []string{alias}
}

// markComponentKitExports keeps unused exports of generated kit components out of the default view.
func markComponentKitExports(project scannedProject, inventory []string, findings []*rule.Finding) {
	folders := jskit.NewSet(componentKitFolders(project, inventory)...).Values()
	if len(folders) == 0 {
		return
	}
	for _, finding := range findings {
		if finding.RuleID() == "unused-export" && finding.String("contextualReason") == "" && insideAny(finding.File(), folders) {
			finding.Set("contextualReason", componentKitReason)
			// Hidden findings must not carry an edit.
			finding.Delete("fix")
			finding.Delete("suggestedRecipe")
		}
	}
}

type componentRegistry struct {
	Schema  string `json:"$schema"`
	Include []string
	Items   []struct {
		Files []struct{ Path, Type, Target string }
	}
}

// Cache missing manifests too. Ordinary duplicates never need a filesystem lookup.
type componentKits map[string]*componentRegistry

func (kits componentKits) installedCopy(known architecturequalitydata.ProjectSources, finding *rule.Finding) bool {
	related, _ := finding.Get("related")
	sites, _ := related.([]any)
	// Even a verified source/installation pair cannot account for a third site.
	if len(sites) != 1 || known.Files == nil {
		return false
	}
	site, _ := sites[0].(*rule.Object)
	if site == nil {
		return false
	}
	source, consumer := finding.File(), site.String("file")
	if !strings.Contains(source, "registry/") {
		source, consumer = consumer, source
		if !strings.Contains(source, "registry/") {
			return false
		}
	}
	prefix, member, found := strings.Cut("/"+source, "/registry/")
	if !found || !fs.ValidPath(source) || !fs.ValidPath(consumer) || strings.Contains("/"+consumer, "/registry/") {
		return false
	}
	root := platformJoin(known.Root, prefix)
	registry := kits.manifest(known.Files, platformJoin(root, "registry.json"))
	if registry == nil || registry.Schema != "https://ui.shadcn.com/schema/registry.json" {
		return false
	}
	collection, file, _ := strings.Cut(member, "/")
	include := "registry/" + collection + "/registry.json"
	if slices.Contains(registry.Include, include) {
		registry = kits.manifest(known.Files, platformJoin(root, include))
	} else {
		file = "registry/" + member
	}
	if registry == nil || !registry.distributes(file, consumer) {
		return false
	}
	original := componentText(known.Files, platformJoin(known.Root, source))
	return original != "" && sameComponent(original, componentText(known.Files, platformJoin(known.Root, consumer)))
}

func (registry *componentRegistry) distributes(file, consumer string) bool {
	for _, item := range registry.Items {
		for _, entry := range item.Files {
			if entry.Path != file || entry.Type != "registry:component" || !fs.ValidPath(entry.Target) {
				continue
			}
			// Installers may mount components under another directory inside the target root.
			root, suffix, _ := strings.Cut(entry.Target, "/")
			parent, matched := strings.CutSuffix("/"+consumer, "/"+suffix)
			if matched && strings.Contains(suffix, "/") && (strings.HasSuffix(parent, "/"+root) || strings.HasSuffix(nodepath.Posix.Dirname(parent), "/"+root)) {
				return true
			}
		}
	}
	return false
}

func (kits componentKits) manifest(files vfs.FS, name string) *componentRegistry {
	registry, cached := kits[name]
	if !cached {
		if json.Unmarshal([]byte(componentText(files, name)), &registry) != nil {
			registry = nil
		}
		kits[name] = registry
	}
	return registry
}

func componentText(files vfs.FS, name string) string {
	const maxBytes = 256 * 1024
	info := files.Stat(name)
	if info == nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return ""
	}
	text, ok := files.ReadFile(name)
	if !ok || len(text) > maxBytes {
		return ""
	}
	return text
}

// A shared helper alone is insufficient. Only allow installers to rewrite import paths.
func sameComponent(original, installed string) bool {
	if original == installed {
		return true
	}
	for original != "" && installed != "" {
		left, remaining, _ := strings.Cut(original, "\n")
		right, rest, _ := strings.Cut(installed, "\n")
		if left != right {
			clause, path, found := strings.Cut(left, " from ")
			other, replacement, rewritten := strings.Cut(right, " from ")
			if !found || !rewritten || clause != other || !(strings.HasPrefix(clause, "import ") || clause == "}") ||
				!moduleSpecifier(path) || !moduleSpecifier(replacement) {
				return false
			}
		}
		original, installed = remaining, rest
	}
	return original == installed
}

func moduleSpecifier(text string) bool {
	text = strings.TrimSuffix(strings.TrimSuffix(text, "\r"), ";")
	return len(text) > 2 && (text[0] == '\'' || text[0] == '"') && text[len(text)-1] == text[0] &&
		!strings.ContainsAny(text[1:len(text)-1], "'\"")
}
