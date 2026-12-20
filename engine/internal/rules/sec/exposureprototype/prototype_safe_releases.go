// Port of lib/security/exposure/prototype-safe-releases.ts.
// Path-write and deep-merge libraries whose later releases skip `__proto__` and `constructor`
// keys. The installed release comes from the compiler's module resolution, as js-yaml.ts reads it.
package exposureprototype

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The first release of each package that skips the prototype keys in merge and path writes.
var firstSafeReleases = map[string]string{
	"lodash":      "4.17.21",
	"lodash-es":   "4.17.21",
	"dot-prop":    "5.1.1",
	"object-path": "0.11.8",
}

const semverMaxLength = 256
const semverMaxSafeInteger = 9007199254740991

// semver's FULL pattern: `v`, MAINVERSION, an optional prerelease and optional build metadata.
var semverFullVersion = jsre.MustCompile(
	`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*))*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`,
	"")

// parsedSemver is the part of a semver SemVer that gte reads: the main numbers and the prerelease identifiers.
type parsedSemver struct {
	main       [3]float64
	prerelease []string
}

// parseSemver is `valid(version)` plus the fields `gte` compares: ok is false when semver does not accept the version.
func parseSemver(version string) (parsed parsedSemver, ok bool) {
	if len(version) > semverMaxLength {
		return parsedSemver{}, false
	}
	match := semverFullVersion.Exec(jskit.Trim(version))
	if match == nil {
		return parsedSemver{}, false
	}
	for index := range parsed.main {
		text, _ := match.Group(index + 1)
		number, _ := jskit.ToNumber(text)
		if number > semverMaxSafeInteger {
			return parsedSemver{}, false
		}
		parsed.main[index] = number
	}
	if text, present := match.Group(4); present && text != "" {
		parsed.prerelease = strings.Split(text, ".")
	}
	return parsed, true
}

// compareIdentifiers is semver's compareIdentifiers: numeric identifiers compare as numbers and sort before the others.
func compareIdentifiers(left string, right string) int {
	leftIsNumber, rightIsNumber := isDigits(left), isDigits(right)
	if leftIsNumber && rightIsNumber {
		leftNumber, _ := jskit.ToNumber(left)
		rightNumber, _ := jskit.ToNumber(right)
		switch {
		case leftNumber == rightNumber:
			return 0
		case leftNumber < rightNumber:
			return -1
		}
		return 1
	}
	switch {
	case left == right:
		return 0
	case leftIsNumber:
		return -1
	case rightIsNumber:
		return 1
	case jskit.CompareStrings(left, right) < 0:
		return -1
	}
	return 1
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, character := range text {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

// gte is `gte(version, other)` of semver for two versions that are valid: version >= other.
func (version parsedSemver) gte(other parsedSemver) bool {
	for index := range version.main {
		if version.main[index] != other.main[index] {
			return version.main[index] > other.main[index]
		}
	}
	// A version without a prerelease is greater than one with.
	if len(version.prerelease) == 0 && len(other.prerelease) == 0 {
		return true
	}
	if len(other.prerelease) == 0 {
		return false
	}
	if len(version.prerelease) == 0 {
		return true
	}
	for index := 0; ; index++ {
		switch {
		case index >= len(version.prerelease) && index >= len(other.prerelease):
			return true
		case index >= len(other.prerelease):
			return true
		case index >= len(version.prerelease):
			return false
		}
		if compared := compareIdentifiers(version.prerelease[index], other.prerelease[index]); compared != 0 {
			return compared > 0
		}
	}
}

// resolutionHost is the ModuleResolutionHost of ts.resolveModuleName: the program's file system.
type resolutionHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host resolutionHost) FS() vfs.FS                  { return host.fileSystem }
func (host resolutionHost) GetCurrentDirectory() string { return host.currentDirectory }

// The contextual reason for a call into `module` when its installed release skips the prototype
// keys. An unknown release, or an older one, gives nil so the finding keeps its level.
func safeReleaseReason(moduleName string, context *model.SecurityRuleContext) *string {
	sourceFile := context.File
	program := context.Program.TS
	var specifier *ast.Node
	for _, candidate := range sourceFile.Imports() {
		if candidate.Text() == moduleName {
			specifier = candidate
			break
		}
	}
	// TypeScript omits CommonJS require calls from the imports of a TS source file.
	mode := core.ResolutionModeCommonJS
	if specifier != nil {
		mode = program.GetModeForUsageLocation(sourceFile, specifier)
	}
	var packageId module.PackageId
	if resolved := program.GetResolvedModule(sourceFile, moduleName, mode); resolved != nil {
		packageId = resolved.PackageId
	}
	if packageId.Name == "" && specifier == nil {
		host := resolutionHost{fileSystem: context.FS(), currentDirectory: context.Scan.CurrentDirectory}
		resolver := module.NewResolver(host, context.Program.Options, "", "")
		if resolved, _ := resolver.ResolveModuleName(moduleName, sourceFile.FileName(), mode, nil); resolved != nil {
			packageId = resolved.PackageId
		}
	}
	firstSafe, listed := firstSafeReleases[packageId.Name]
	if packageId.Name == "" || !listed {
		return nil
	}
	installed, valid := parseSemver(packageId.Version)
	if !valid {
		return nil
	}
	first, _ := parseSemver(firstSafe)
	if !installed.gte(first) {
		return nil
	}
	reason := "The installed " + packageId.Name + " " + packageId.Version + " skips `__proto__` and `constructor` keys; confirm no older copy is bundled."
	return &reason
}
