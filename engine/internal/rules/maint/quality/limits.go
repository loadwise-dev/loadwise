// Port of lib/maintainability/quality/limits.ts.
package quality

import (
	"path/filepath"

	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// DefaultLimits are the defaults for the size rules; the "maintainability" config section can override each one under
// "limits". Read-only.
var DefaultLimits = model.SizeLimits{LargeModuleLines: 600, LargeClassMembers: 30, LongParameterCount: 5}

// resolvePath is path.resolve(root, file): the file as it is when absolute, otherwise below root.
func resolvePath(root string, file string) string {
	if filepath.IsAbs(file) {
		return filepath.Clean(file)
	}
	resolved, err := filepath.Abs(filepath.Join(root, file))
	if err != nil {
		return filepath.Clean(filepath.Join(root, file))
	}
	return resolved
}

// ConfiguredLimits builds the per-file limits lookup (file is relative to root).
func ConfiguredLimits(settings *model.LoadwiseSettings, root string, legacy model.SizeLimits) func(file string) model.AnalysisLimits {
	base := root
	if settings.Filename != nil && *settings.Filename != "" {
		base = filepath.Dir(*settings.Filename)
	}
	return func(file string) model.AnalysisLimits {
		relative := system.RelativePosix(base, resolvePath(root, file))
		// option is the nested function of the TS: a number-valued rule option, nil when it is any other value.
		option := func(ruleID string, key string) *int {
			options := settings.RuleOptions(ruleID, relative)
			if options == nil {
				return nil
			}
			value, found := options.Get(key)
			if !found || value.Kind != model.RuleOptionKindNumber {
				return nil
			}
			number := int(value.Number)
			return &number
		}
		orLegacy := func(value *int, legacyValue int) int {
			if value == nil {
				return legacyValue
			}
			return *value
		}
		var allowedConsoleMethods []string
		if options := settings.RuleOptions("stray-console", relative); options != nil {
			if allowedMethods, found := options.Get("allowedMethods"); found && allowedMethods.Kind == model.RuleOptionKindStrings {
				allowedConsoleMethods = allowedMethods.Strings
			}
		}
		return model.AnalysisLimits{
			AllowedConsoleMethods: allowedConsoleMethods,
			SizeLimits: model.SizeLimits{
				LargeModuleLines:   orLegacy(option("large-module", "maxLines"), legacy.LargeModuleLines),
				LargeClassMembers:  orLegacy(option("large-class", "maxMethods"), legacy.LargeClassMembers),
				LongParameterCount: orLegacy(option("long-parameter-list", "maxParams"), legacy.LongParameterCount),
			},
			MaxClassLines:     option("large-class", "maxLines"),
			MaxDepth:          option("deep-control-flow", "maxDepth"),
			MaxComplexity:     option("high-branch-complexity", "maxComplexity"),
			MinDuplicateNodes: option("duplicate-implementation", "minNodes"),
		}
	}
}
