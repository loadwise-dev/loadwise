package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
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
		aliases, isObject := asJSONObject(valueOf(readConfig(project.fileSystem, project.root, file), "aliases"))
		if !isObject {
			continue
		}
		alias, _ := valueOf(aliases, "ui").(string)
		if components, _ := valueOf(aliases, "components").(string); alias == "" && components != "" {
			alias = components + "/ui"
		}
		directory := nodepath.Posix.Dirname(file)
		for _, folder := range kitFolderCandidates(alias) {
			folders = append(folders, nodepath.Posix.Join(directory, folder))
		}
	}
	return folders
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
