package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// configuredLoad is what the configuration of one tool in one package loads without an import.
type configuredLoad struct {
	holds  func(relative string) bool
	reason string
}

type loadingPackage struct {
	project   scannedProject
	inventory map[string]bool
	directory string
	manifest  jsonObject
}

// explainLoadedByConfiguration hides the unused files that the configuration of a framework, a build tool or the file
// itself names as loaded. usages belongs to scripts, position by position.
func explainLoadedByConfiguration(project scannedProject, inventory, scripts []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	var open []*rule.Finding
	for _, finding := range findings {
		if finding.RuleID() == "unreferenced-file" && finding.String("contextualReason") == "" {
			open = append(open, finding)
		}
	}
	if len(open) == 0 {
		return
	}
	present := fileSet(inventory)
	loads := packageLoads{project: project, inventory: present, byDirectory: map[string][]configuredLoad{}}
	for _, finding := range open {
		if reason := loads.reasonFor(finding.File()); reason != "" {
			hideUnused(finding, reason)
		} else if reason := nestedNextReason(project, present, finding.File()); reason != "" {
			hideUnused(finding, reason)
		} else if reason := selfDescribedReason(project, present, finding.File()); reason != "" {
			hideUnused(finding, reason)
		}
	}
	open = slices.DeleteFunc(open, func(finding *rule.Finding) bool { return finding.String("contextualReason") != "" })
	if len(open) == 0 {
		return
	}
	explainAutoImportModules(project, inventory, open)
	explainRuntimeGeneratorImports(project, inventory, open)
	if len(scripts) == len(usages) {
		explainBundlerAliases(project, inventory, scripts, usages, open)
	}
}

type packageLoads struct {
	project     scannedProject
	inventory   map[string]bool
	byDirectory map[string][]configuredLoad
}

// reasonFor asks every package above the file.
func (loads *packageLoads) reasonFor(file string) string {
	for directory := nodepath.Posix.Dirname(file); ; directory = nodepath.Posix.Dirname(directory) {
		relative := strings.TrimPrefix(file, directory+"/")
		if directory == "." {
			relative = file
		}
		for _, load := range loads.of(directory) {
			if load.holds(relative) {
				return load.reason
			}
		}
		if directory == "." {
			return ""
		}
	}
}

func (loads *packageLoads) of(directory string) []configuredLoad {
	if known, ok := loads.byDirectory[directory]; ok {
		return known
	}
	var found []configuredLoad
	manifest := nodepath.Posix.Join(directory, "package.json")
	if loads.inventory[manifest] || loads.project.fileSystem.FileExists(platformJoin(loads.project.root, manifest)) {
		here := loadingPackage{project: loads.project, inventory: loads.inventory, directory: directory, manifest: loads.project.readConfig(manifest)}
		for _, tool := range []func(loadingPackage) []configuredLoad{oclifLoads, eeCoreLoads, plasmoLoads, reactScriptsLoads, sailsLoads, umiLoads, vitePressLoads, pipedreamLoads} {
			found = append(found, tool(here)...)
		}
	}
	loads.byDirectory[directory] = found
	return found
}

func matching(pattern *regexp.Regexp, reason string) []configuredLoad {
	return []configuredLoad{{holds: pattern.MatchString, reason: reason}}
}

func (here loadingPackage) declares(names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return declaresDependency(here.manifest, name) })
}

func (here loadingPackage) major(name string) string {
	for _, section := range []string{"dependencies", "devDependencies"} {
		if dependencies, isObject := asJSONObject(valueOf(here.manifest, section)); isObject {
			if version, isText := valueOf(dependencies, name).(string); isText {
				return firstNumber.FindString(version)
			}
		}
	}
	return ""
}

// oclifLoads reads the `oclif` key: every module of the commands folder is a command, and each hook names its module.
// The paths point at the build output, so they are read as their sources.
func oclifLoads(here loadingPackage) []configuredLoad {
	config, isObject := asJSONObject(valueOf(here.manifest, "oclif"))
	if !isObject {
		return nil
	}
	reason := "The `oclif` configuration in " + nodepath.Posix.Join(here.directory, "package.json") + " loads this file as a "
	var loads []configuredLoad
	commands := valueOf(config, "commands")
	if options, isOptions := asJSONObject(commands); isOptions {
		if strategy, _ := valueOf(options, "strategy").(string); strategy == "explicit" || strategy == "single" {
			loads = append(loads, here.builtModule(valueOf(options, "target"), reason+"command, so no import is expected.")...)
		}
		commands = valueOf(options, "target")
		if strategy, _ := valueOf(options, "strategy").(string); strategy != "pattern" {
			commands = nil
		}
	}
	if folder, isText := commands.(string); isText {
		loads = append(loads, here.builtFolder(folder, reason+"command, so no import is expected.")...)
	}
	for _, entry := range hookEntries(config) {
		loads = append(loads, here.builtModule(entry, reason+"hook, so no import is expected.")...)
	}
	return loads
}

// hookEntries are the modules that the `hooks` key names, one or a list for each hook.
func hookEntries(config jsonObject) []any {
	hooks, isHooks := asJSONObject(valueOf(config, "hooks"))
	if !isHooks {
		return nil
	}
	var entries []any
	for _, hook := range objectValues(hooks) {
		if list, isList := hook.([]any); isList {
			entries = append(entries, list...)
		} else {
			entries = append(entries, hook)
		}
	}
	for index, entry := range entries {
		if options, isOptions := asJSONObject(entry); isOptions {
			entries[index] = valueOf(options, "target")
		}
	}
	return entries
}

// sourcesOf are the places that a path of the build output can come from, the source folders first.
func sourcesOf(built string) []string {
	stems := entryStems(strings.TrimSuffix(nodepath.Posix.Normalize(built), "/"))
	slices.SortStableFunc(stems, func(left, right string) int {
		return boolRank(strings.HasPrefix(right, "src/")) - boolRank(strings.HasPrefix(left, "src/"))
	})
	return stems
}

func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (here loadingPackage) builtModule(entry any, reason string) []configuredLoad {
	path, isText := entry.(string)
	if !isText {
		return nil
	}
	if extension := nodepath.Posix.Extname(path); extension == ".js" || extension == ".mjs" || extension == ".cjs" {
		path = strings.TrimSuffix(path, extension)
	}
	for _, stem := range sourcesOf(path) {
		for _, suffix := range []string{".ts", ".tsx", ".js", ".mjs", ".cjs", ".mts", ".cts", "/index.ts", "/index.js"} {
			if source := stem + suffix; here.inventory[nodepath.Posix.Join(here.directory, source)] {
				return []configuredLoad{{holds: func(relative string) bool { return relative == source }, reason: reason}}
			}
		}
	}
	return nil
}

func (here loadingPackage) builtFolder(folder, reason string) []configuredLoad {
	for _, stem := range sourcesOf(folder) {
		prefix := nodepath.Posix.Join(here.directory, stem) + "/"
		for file := range here.inventory {
			if strings.HasPrefix(file, prefix) {
				return []configuredLoad{{holds: func(relative string) bool { return strings.HasPrefix(relative, stem+"/") }, reason: reason}}
			}
		}
	}
	return nil
}

var (
	eeControllers = regexp.MustCompile(`^electron/controller/`)
	eeServices    = regexp.MustCompile(`^electron/service/`)
	// Plasmo makes an extension page, script or message handler from each of these names.
	plasmoEntries = regexp.MustCompile(`^(?:src/)?(?:(?:popup|options|newtab|sidepanel|devtools|background|content)(?:/index)?|(?:contents|tabs)/[^/]+|background/(?:messages|ports)/.+)\.[cm]?[jt]sx?$`)
	// Create React App takes the proxy of its development server from a `.js` file only.
	reactScriptsFiles = regexp.MustCompile(`^src/(?:setupProxy\.js|setupTests\.[jt]sx?)$`)
	umiFiles          = regexp.MustCompile(`^(?:src/(?:app|global)\.[jt]sx?|config/config(?:\.\w+)?\.[jt]s)$`)
	umiAccess         = regexp.MustCompile(`^src/access\.[jt]sx?$`)
	umiLoading        = regexp.MustCompile(`^src/loading\.[jt]sx?$`)
)

// eeCoreLoads covers electron-egg: its core loads every controller, and before version 4 every service too. A
// job runs only where a call names its path.
func eeCoreLoads(here loadingPackage) []configuredLoad {
	if !here.declares("ee-core") {
		return nil
	}
	loads := matching(eeControllers, "ee-core loads every module of electron/controller by its path, so no import is expected.")
	if major := here.major("ee-core"); major == "1" || major == "2" || major == "3" {
		loads = append(loads, matching(eeServices, "ee-core loads every module of electron/service by its path, so no import is expected.")...)
	}
	return loads
}

func plasmoLoads(here loadingPackage) []configuredLoad {
	if !here.declares("plasmo") {
		return nil
	}
	hasSources := here.holdsFolder("src")
	return []configuredLoad{{reason: "Plasmo builds an extension entry from a file with this name, so no import is expected.", holds: func(relative string) bool {
		// A src folder replaces the root as the place of the entries.
		return plasmoEntries.MatchString(relative) && (!hasSources || strings.HasPrefix(relative, "src/"))
	}}}
}

func (here loadingPackage) holdsFolder(folder string) bool {
	prefix := nodepath.Posix.Join(here.directory, folder) + "/"
	for file := range here.inventory {
		if strings.HasPrefix(file, prefix) {
			return true
		}
	}
	return false
}

func (here loadingPackage) holdsFile(names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return here.inventory[nodepath.Posix.Join(here.directory, name)] })
}

func reactScriptsLoads(here loadingPackage) []configuredLoad {
	if !here.declares("react-scripts") {
		return nil
	}
	return matching(reactScriptsFiles, "react-scripts loads a file with this path by convention, so no import is expected.")
}

// umiLoads covers the files that Umi takes by name. The access file needs the plugin that Umi Max brings, the loading
// file needs Umi 4, and a `.umirc` file at the root replaces the configuration folder.
func umiLoads(here loadingPackage) []configuredLoad {
	hasMax := here.declares("@umijs/max")
	if !hasMax && !here.declares("umi") {
		return nil
	}
	replacesConfig := here.holdsFile(".umirc.ts", ".umirc.js")
	hasAccess := hasMax || here.declares("@umijs/plugins", "@umijs/plugin-access", "@umijs/preset-react")
	hasLoading := hasMax || here.major("umi") == "4"
	return []configuredLoad{{reason: "Umi loads a file with this path by convention, so no import is expected.", holds: func(relative string) bool {
		return umiFiles.MatchString(relative) && !(replacesConfig && strings.HasPrefix(relative, "config/")) ||
			hasAccess && umiAccess.MatchString(relative) || hasLoading && umiLoading.MatchString(relative)
	}}}
}

var vitePressPaths = regexp.MustCompile(`\.paths\.[cm]?[jt]s$`)

// vitePressLoads covers dynamic routes: `[name].paths.ts` supplies the parameters of the page `[name].md`.
func vitePressLoads(here loadingPackage) []configuredLoad {
	if !here.declares("vitepress") {
		return nil
	}
	return []configuredLoad{{reason: "VitePress loads this file for the dynamic route of the page beside it, so no import is expected.", holds: func(relative string) bool {
		page := vitePressPaths.ReplaceAllString(relative, ".md")
		return page != relative && strings.Contains(page, "[") && here.inventory[nodepath.Posix.Join(here.directory, page)]
	}}}
}

// A manifest with nothing but these fields only sets how Node reads the folder.
var markerFields = []string{"type", "sideEffects"}

func isMarkerManifest(manifest jsonObject) bool {
	keys := objectKeys(manifest)
	return len(keys) > 0 && !slices.ContainsFunc(keys, func(key string) bool { return !slices.Contains(markerFields, key) })
}

// nestedNextReason covers a Next.js application whose source folder holds a marker manifest, which hides the
// dependencies of the application from the files below it.
func nestedNextReason(project scannedProject, inventory map[string]bool, file string) string {
	passedMarker := false
	for directory := nodepath.Posix.Dirname(file); ; directory = nodepath.Posix.Dirname(directory) {
		manifest := nodepath.Posix.Join(directory, "package.json")
		hasManifest := inventory[manifest]
		if hasManifest && !isMarkerManifest(project.readConfig(manifest)) {
			if passedMarker && isNextRoute(project.readConfig(manifest), inventory, directory, file) {
				return "Next.js loads this file of the application in " + manifest + " by its path, so no import is expected."
			}
			return ""
		}
		passedMarker = passedMarker || hasManifest
		if directory == "." {
			return ""
		}
	}
}

// isNextRoute is whether the application of this manifest and folder loads the file by its path.
func isNextRoute(manifest jsonObject, inventory map[string]bool, directory, file string) bool {
	relative := strings.TrimPrefix(file, directory+"/")
	if directory == "." {
		relative = file
	}
	return declaresDependency(manifest, "next") && hasNextConfig(inventory, directory) &&
		(nextAppRoute.Test(relative) || nextConvention.Test(relative))
}

func hasNextConfig(inventory map[string]bool, directory string) bool {
	return slices.ContainsFunc([]string{"js", "mjs", "cjs", "ts", "mts"}, func(extension string) bool {
		return inventory[nodepath.Posix.Join(directory, "next.config."+extension)]
	})
}
