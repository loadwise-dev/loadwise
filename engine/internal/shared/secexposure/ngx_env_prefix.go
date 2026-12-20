// Port of lib/security/exposure/ngx-env-prefix.ts.
// Whether @ngx-env/builder still embeds an `NG_APP_` variable. A custom `ngxEnv.prefix` in angular.json
// is a regular expression that replaces the default, so `NG_APP_` reads count only when it matches them.
// Any configured build of the project that owns the file can expose the value. A file outside
// every project root is held to every prefix in the workspace.
package secexposure

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// PrefixMatch is the answer of NgxEnvPrefixMatch.
type PrefixMatch string

const (
	PrefixMatchMatches  PrefixMatch = "matches"
	PrefixMatchExcludes PrefixMatch = "excludes"
	PrefixMatchUnknown  PrefixMatch = "unknown"
)

var literalPrefix = jsre.MustCompile(`^[A-Za-z0-9_]*$`, "")

type angularWorkspace struct {
	config    any
	directory string
}

// readAngularWorkspace reads angular.json with its objects in Object.keys order (ParseJsonFileOrdered), which
// owningProject needs to break ties and buildPrefixes keeps for Object.values.
func readAngularWorkspace(fileSystem vfs.FS, fileName string) (angularWorkspace, bool) {
	directory := directoryOfFile(fileName)
	for {
		if config, err := system.ParseJsonFileOrdered(fileSystem, tspath.CombinePaths(directory, "angular.json")); err == nil {
			return angularWorkspace{config: config, directory: directory}, true
		}
		// No readable angular.json here; the workspace may sit higher up.
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return angularWorkspace{}, false
		}
		directory = parent
	}
}

// recordOf is the isRecord guard for a decoded JSON value.
func recordOf(value any) (*jskit.Map[string, any], bool) {
	record, ok := value.(*jskit.Map[string, any])
	return record, ok
}

// member is `record[key]`: nil (undefined) when the key is absent.
func member(record *jskit.Map[string, any], key string) any {
	value, _ := record.Get(key)
	return value
}

func optionPrefixes(options any) []any {
	optionRecord, ok := recordOf(options)
	if !ok {
		return nil
	}
	ngxEnv, ok := recordOf(member(optionRecord, "ngxEnv"))
	if !ok || !ngxEnv.Has("prefix") {
		return nil
	}
	prefix := member(ngxEnv, "prefix")
	if prefixes, isArray := prefix.([]any); isArray {
		return prefixes
	}
	return []any{prefix}
}

func buildPrefixes(project any) []any {
	projectRecord, ok := recordOf(project)
	if !ok {
		return nil
	}
	targetsValue := member(projectRecord, "architect")
	if targetsValue == nil {
		targetsValue = member(projectRecord, "targets")
	}
	targets, ok := recordOf(targetsValue)
	if !ok {
		return nil
	}
	build, ok := recordOf(member(targets, "build"))
	if !ok {
		return nil
	}
	prefixes := append([]any{}, optionPrefixes(member(build, "options"))...)
	if configurations, isRecord := recordOf(member(build, "configurations")); isRecord {
		for _, configuration := range configurations.Values() {
			prefixes = append(prefixes, optionPrefixes(configuration)...)
		}
	}
	return prefixes
}

func workspaceProjects(workspace angularWorkspace) (*jskit.Map[string, any], bool) {
	config, ok := recordOf(workspace.config)
	if !ok {
		return nil, false
	}
	return recordOf(member(config, "projects"))
}

func workspacePrefixes(workspace angularWorkspace) []any {
	projects, ok := workspaceProjects(workspace)
	if !ok {
		return buildPrefixes(workspace.config)
	}
	prefixes := []any{}
	for _, project := range projects.Values() {
		prefixes = append(prefixes, buildPrefixes(project)...)
	}
	return prefixes
}

// The project whose `root` holds the file, the deepest one when roots nest; the first one in angular.json order when
// two roots are equally deep.
func owningProject(workspace angularWorkspace, fileName string) (any, bool) {
	projects, ok := workspaceProjects(workspace)
	if !ok {
		return nil, false
	}
	relative := system.NormalizeSlashes(system.RelativePosix(workspace.directory, fileName))
	var owner any
	hasOwner := false
	ownerRootLength := -1
	for _, project := range projects.Values() {
		projectRecord, isRecord := recordOf(project)
		if !isRecord {
			continue
		}
		rootValue, isString := member(projectRecord, "root").(string)
		if !isString {
			continue
		}
		root := strings.TrimRight(strings.TrimPrefix(system.NormalizeSlashes(rootValue), "./"), "/")
		holdsFile := root == "" || root == "." || strings.HasPrefix(relative, root+"/")
		if holdsFile && jskit.Length(root) > ownerRootLength {
			owner, hasOwner = project, true
			ownerRootLength = jskit.Length(root)
		}
	}
	return owner, hasOwner
}

// Match literals, flat alternatives and one group of flat alternatives without evaluating regex code.
// Other regex constructs require more coverage than this rule can prove from the configuration.
func matchesPrefix(name string, prefix any) PrefixMatch {
	prefixText, isString := prefix.(string)
	if !isString {
		return PrefixMatchUnknown
	}
	pattern := strings.TrimPrefix(prefixText, "^")
	openIndex := strings.Index(pattern, "(")
	closeIndex := strings.LastIndex(pattern, ")")
	leading, trailing := "", ""
	if openIndex >= 0 {
		leading = pattern[:openIndex]
		trailing = pattern[closeIndex+1:]
	}
	start := 0
	if openIndex >= 0 {
		start = openIndex + 1
		if strings.HasPrefix(pattern[openIndex:], "(?:") {
			start = openIndex + 3
		}
	}
	if openIndex >= 0 && closeIndex < start {
		return PrefixMatchUnknown
	}
	alternativesText := pattern
	if openIndex >= 0 {
		alternativesText = pattern[start:closeIndex]
	}
	alternatives := strings.Split(alternativesText, "|")
	if !literalPrefix.Test(leading) || !literalPrefix.Test(trailing) || slices.ContainsFunc(alternatives, func(alternative string) bool {
		return !literalPrefix.Test(alternative)
	}) {
		return PrefixMatchUnknown
	}
	if !strings.HasPrefix(name, leading) {
		return PrefixMatchExcludes
	}
	afterLeading := name[len(leading):]
	matches := slices.ContainsFunc(alternatives, func(alternative string) bool {
		return strings.HasPrefix(afterLeading, alternative) && strings.HasPrefix(afterLeading[len(alternative):], trailing)
	})
	if matches {
		return PrefixMatchMatches
	}
	return PrefixMatchExcludes
}

// NgxEnvPrefixMatch is ngxEnvPrefixMatch: whether @ngx-env/builder still embeds an `NG_APP_` variable.
func NgxEnvPrefixMatch(fileSystem vfs.FS, fileName string, name string) PrefixMatch {
	workspace, found := readAngularWorkspace(fileSystem, fileName)
	if !found {
		return PrefixMatchMatches
	}
	project, hasProject := owningProject(workspace, fileName)
	var prefixes []any
	if hasProject {
		prefixes = buildPrefixes(project)
	} else {
		prefixes = workspacePrefixes(workspace)
	}
	if len(prefixes) == 0 {
		return PrefixMatchMatches
	}
	outcomes := make([]PrefixMatch, len(prefixes))
	for index, prefix := range prefixes {
		outcomes[index] = matchesPrefix(name, prefix)
	}
	if hasProject && slices.Contains(outcomes, PrefixMatchMatches) {
		return PrefixMatchMatches
	}
	if !hasProject && slices.Contains(outcomes, PrefixMatchExcludes) {
		return PrefixMatchExcludes
	}
	if slices.Contains(outcomes, PrefixMatchUnknown) {
		return PrefixMatchUnknown
	}
	if !hasProject {
		return PrefixMatchMatches
	}
	return PrefixMatchExcludes
}
