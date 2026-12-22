// Port of lib/maintainability/unused/unresolved-project-paths.ts.
// Relative and aliased imports the module resolver could not follow. Files they name lose usage
// evidence, so findings there carry a reason instead of reading as certain.
package architecture

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

type UnresolvedProjectPath struct {
	File      string
	Specifier string
	// Directory is where the missing evidence could be: a project folder, or `.` for the whole project.
	Directory string
}

// Go's regexp is enough for the two patterns below: they have only escaped dots and slashes and anchors.
var relativeSpecifier = regexp.MustCompile(`^\.\.?/`)

// `@/x` and `~/x` from tsconfig `paths` or a bundler alias, and `#x` from package.json `imports`.
var projectAlias = regexp.MustCompile(`^(?:[@~]/|#)`)

// Imports a bundler handles itself, which the TypeScript resolver does not follow.
var assetSpecifier = jsre.MustCompile(
	`\.(?:css|scss|sass|less|styl|svg|png|jpe?g|gif|webp|avif|ico|json|vue|svelte|astro|mdx?|html|txt|woff2?|ttf|otf|eot|mp[34]|webm|wasm|ya?ml|graphql|gql|csv|xml)(?:[?#].*)?$`,
	"i",
)

// Nuxt and Nitro modules the framework generates, which no project file backs.
var frameworkVirtualModule = regexp.MustCompile(`^#(?:imports|app|components|build|internal|nitro|head|vue-router)(?:/|$)`)

// An alias the file's tsconfig `paths` maps only affects the folders it names, such as a code-generated
// module under one package's src, rather than every package of the project.
func missingEvidenceDirectories(unresolved model.UnresolvedImport, file string) []string {
	specifier := unresolved.Specifier
	if assetSpecifier.Test(specifier) || frameworkVirtualModule.MatchString(specifier) {
		return []string{}
	}
	if unresolved.AliasTargets != nil {
		directories := []string{}
		for _, target := range unresolved.AliasTargets {
			directories = append(directories, nodepath.Posix.Dirname(target))
		}
		return directories
	}
	if projectAlias.MatchString(specifier) {
		return []string{"."}
	}
	if !relativeSpecifier.MatchString(specifier) {
		return []string{}
	}
	return []string{nodepath.Posix.Dirname(nodepath.Posix.Join(nodepath.Posix.Dirname(file), specifier))}
}

// WithAliasTargets records where the file's tsconfig `paths` aliases place each unresolved aliased import.
// aliasPaths may be nil.
func WithAliasTargets(unresolved []model.UnresolvedImport, aliasPaths AliasPaths) []model.UnresolvedImport {
	if aliasPaths == nil {
		return unresolved
	}
	mapped := make([]model.UnresolvedImport, 0, len(unresolved))
	for _, item := range unresolved {
		if aliasTargets, ok := aliasPaths(item.Specifier); ok {
			if aliasTargets == nil {
				aliasTargets = []string{}
			}
			item.AliasTargets = aliasTargets
		}
		mapped = append(mapped, item)
	}
	return mapped
}

// UnresolvedProjectPaths is the unresolved imports of one file that name project code, once per folder they may affect.
func UnresolvedProjectPaths(file string, unresolved []model.UnresolvedImport, isWorkspacePackage func(specifier string) bool) []UnresolvedProjectPath {
	byDirectory := jskit.NewMap[string, UnresolvedProjectPath]()
	for _, item := range unresolved {
		specifier := item.Specifier
		for _, directory := range missingEvidenceDirectories(item, file) {
			if byDirectory.Has(directory) || isWorkspacePackage(specifier) {
				continue
			}
			byDirectory.Set(directory, UnresolvedProjectPath{File: file, Specifier: specifier, Directory: directory})
		}
	}
	return byDirectory.Values()
}

func UnresolvedReason(path UnresolvedProjectPath) string {
	return "The import of `" + path.Specifier + "` in " + path.File + " could not be resolved, so usage of files here may be missing."
}
