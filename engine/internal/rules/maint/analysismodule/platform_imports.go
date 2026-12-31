package analysismodule

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Metro loads `X.ios.tsx` and its siblings for an import of `./X`, which names none of them. `windows` and `macos`
// are the platforms of react-native-windows and react-native-macos.
var desktopVariant = regexp.MustCompile(`\.(?:windows|macos)\.[cm]?[jt]sx?$`)

var platformVariant = regexp.MustCompile(`\.(?:ios|android|native|web|windows|macos)(\.[cm]?[jt]sx?)$`)

var platformSuffixes = []string{".ios", ".android", ".native", ".web", ".windows", ".macos"}

// The resolved file alone cannot distinguish ./Menu.windows from ./Menu with moduleSuffixes.
func namesPlatform(specifier, target string) bool {
	if path.Ext(specifier) == "" {
		return false
	}
	// A path such as ./Panel.windows can also name a folder with index variants.
	variant := withoutExtension(path.Base(target))
	name := path.Base(specifier)
	return (name == variant || withoutExtension(name) == variant) && slices.Contains(platformSuffixes, path.Ext(variant))
}

// platformGroups is the platform variants of each module path without its platform and extension, together with
// the file without a platform that the other platforms load.
type platformGroups struct {
	variants map[string][]string
	// names is the last segment an import of a group can end with.
	names map[string]bool
}

func withoutExtension(file string) string {
	return strings.TrimSuffix(file, path.Ext(file))
}

func groupPlatformVariants(files []string) platformGroups {
	groups := platformGroups{variants: map[string][]string{}, names: map[string]bool{}}
	for _, file := range files {
		if !platformVariant.MatchString(file) {
			continue
		}
		base := withoutExtension(platformVariant.ReplaceAllString(file, "$1"))
		groups.variants[base] = append(groups.variants[base], file)
		groups.names[path.Base(base)] = true
		if path.Base(base) == "index" {
			groups.names[path.Base(path.Dir(base))] = true
		}
	}
	for _, file := range files {
		base := withoutExtension(file)
		if !platformVariant.MatchString(file) && len(groups.variants[base]) > 0 {
			groups.variants[base] = append(groups.variants[base], file)
		}
	}
	return groups
}

// of is the other files of the target's group. The target can be a variant: `moduleSuffixes` resolves `./X` to one.
func (groups platformGroups) of(target string) []string {
	return slices.DeleteFunc(slices.Clone(groups.containing(target)), func(member string) bool { return member == target })
}

func (groups platformGroups) containing(file string) []string {
	return groups.variants[withoutExtension(platformVariant.ReplaceAllString(file, "$1"))]
}

func dependsOnReactNative(project scannedProject, inventory []string) bool {
	for _, file := range inventory {
		if nodepath.Posix.Basename(file) == "package.json" && declaresDependency(project.readConfig(file), "react-native") {
			return true
		}
	}
	return false
}

func declaresDependency(manifest jsonObject, name string) bool {
	for _, section := range []string{"dependencies", "devDependencies", "peerDependencies"} {
		if object, isObject := asJSONObject(valueOf(manifest, section)); isObject && object.Has(name) {
			return true
		}
	}
	return false
}

// loadedByPlatform drops the desktop variants outside React Native packages: in a Node package of the same
// repository nothing loads `X.windows.ts` for `./X`.
func loadedByPlatform(project scannedProject, files projectFiles) []string {
	if !slices.ContainsFunc(files.jsFiles, desktopVariant.MatchString) {
		return files.jsFiles
	}
	packages := map[string]bool{}
	for _, file := range files.inventory {
		if nodepath.Posix.Basename(file) == "package.json" {
			packages[path.Dir(file)] = declaresDependency(project.readConfig(file), "react-native")
		}
	}
	return slices.DeleteFunc(slices.Clone(files.jsFiles), func(file string) bool {
		return desktopVariant.MatchString(file) && !nearestPackageIsNative(packages, file)
	})
}

func nearestPackageIsNative(packages map[string]bool, file string) bool {
	for directory := path.Dir(file); ; directory = path.Dir(directory) {
		native, isPackage := packages[directory]
		if isPackage || directory == path.Dir(directory) {
			return native
		}
	}
}

// addPlatformImports makes an import of a module use every platform variant of it, in a React Native project.
func addPlatformImports(project scannedProject, files projectFiles, componentFiles []string, input *rootunused.UnusedModulesInput) {
	groups := groupPlatformVariants(loadedByPlatform(project, files))
	if len(groups.variants) == 0 || !dependsOnReactNative(project, files.inventory) {
		return
	}
	var resolve model.SpecifierResolver
	// variantsNamedBy is what an unresolved import such as `./X` loads when only `X.ios.tsx` and its siblings exist.
	variantsNamedBy := func(specifier, importer string) []string {
		if !groups.names[path.Base(specifier)] {
			return nil
		}
		if resolve == nil {
			resolve = project.host.CreateResolver(project.root, files.jsFiles, componentFiles).Resolve
		}
		for _, suffix := range platformSuffixes {
			for _, candidate := range []string{specifier + suffix, specifier + "/index" + suffix} {
				if found, _ := resolve(candidate, platformJoin(project.root, importer), nil, nil); found != "" {
					return groups.containing(found)
				}
			}
		}
		return nil
	}
	expand := func(importer string, usage model.ModuleUsage) model.ModuleUsage {
		imports := slices.Clone(usage.Imports)
		for _, item := range usage.Imports {
			if item.ExplicitPlatform {
				continue
			}
			for _, variant := range groups.of(item.To) {
				imports = append(imports, model.ModuleImport{To: variant, Names: item.Names})
			}
		}
		unresolved := []model.UnresolvedImport{}
		for _, item := range usage.Unresolved {
			variants := variantsNamedBy(item.Specifier, importer)
			if len(variants) == 0 {
				unresolved = append(unresolved, item)
				continue
			}
			for _, variant := range variants {
				imports = append(imports, model.ModuleImport{To: variant, Names: item.Names})
			}
		}
		reexports := slices.Clone(usage.Reexports)
		for _, item := range usage.Reexports {
			if item.ExplicitPlatform {
				continue
			}
			for _, variant := range groups.of(item.To) {
				item.To = variant
				reexports = append(reexports, item)
			}
		}
		usage.Imports, usage.Unresolved, usage.Reexports = imports, unresolved, reexports
		return usage
	}
	usages := slices.Clone(input.Usages)
	for index := range usages {
		usages[index] = expand(input.Files[index], usages[index])
	}
	input.Usages = usages
	for index := range input.ImporterUsages {
		input.ImporterUsages[index] = expand(input.ImporterFiles[index], input.ImporterUsages[index])
	}
}
