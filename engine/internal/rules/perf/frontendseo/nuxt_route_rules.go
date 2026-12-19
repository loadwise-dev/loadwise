// Port of lib/performance/frontend/seo/nuxt-route-rules.ts.
package frontendseo

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var routeGroupSegment = jsre.MustCompile(`^\([\p{L}\p{N}_-]+\)$`, "u")
var catchAllSegment = jsre.MustCompile(`^\[\[?\.\.\.`, "")

// A catch-all page serves any number of segments, so only /** and prefix patterns cover all of its paths.
const multiSegment = "**"

// The URL pattern a page serves: a route group adds no segment, a dynamic segment matches one, and a catch-all many.
func pageRoutePath(segments []string) string {
	parts := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch {
		case routeGroupSegment.Test(segment):
			continue
		case catchAllSegment.Test(segment):
			segment = multiSegment
		case strings.HasPrefix(segment, "["):
			segment = "*"
		}
		parts = append(parts, segment)
	}
	if len(parts) > 0 && parts[len(parts)-1] == "index" {
		parts = parts[:len(parts)-1]
	}
	return "/" + strings.Join(parts, "/")
}

func routeRuleMatches(pattern, routePath string) bool {
	if pattern == "/**" || pattern == routePath {
		return true
	}
	if pattern == "/*" {
		return routePath == "/" || (!strings.Contains(jskit.Slice(routePath, 1, jskit.Length(routePath)), "/") && routePath != "/"+multiSegment)
	}
	segments := strings.Split(pattern, "/")
	route := strings.Split(routePath, "/")
	prefix := segments[len(segments)-1] == multiSegment
	if prefix {
		segments = segments[:len(segments)-1]
	}
	if !prefix && len(segments) != len(route) {
		return false
	}
	for index, segment := range segments {
		if index >= len(route) {
			return false
		}
		if segment == "*" {
			if route[index] == "" || route[index] == multiSegment {
				return false
			}
		} else if segment != route[index] {
			return false
		}
	}
	return true
}

// Nitro resolves route rules through a radix tree and applies the most specific match last, so an exact route beats a
// longer prefix, a longer prefix beats a shorter one, and both beat the single-segment and catch-all patterns.
func routeRuleSpecificity(pattern, routePath string) (int, bool) {
	const (
		exactBase    = 100_000
		prefixBase   = 1_000
		wildcardBase = 50_000
	)
	switch {
	case !routeRuleMatches(pattern, routePath):
		return 0, false
	case pattern == "/**":
		return 0, true
	case pattern == "/*":
		return 1, true
	case pattern == routePath:
		return exactBase + jskit.Length(routePath), true
	case strings.HasSuffix(pattern, "/**"):
		return prefixBase + jskit.Length(pattern), true
	default:
		return wildcardBase + jskit.Length(pattern), true
	}
}

type matchingRouteRule struct {
	specificity int
	rule        *ast.Node // nil for an unknown rule
}

func collectMatchingRouteRules(rulesExpr *ast.Node, routePath string, byPattern *jskit.Map[string, matchingRouteRule]) bool {
	for _, property := range rulesExpr.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		key, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if key == "" {
			return false
		}
		specificity, matches := routeRuleSpecificity(key, routePath)
		if !matches {
			continue
		}
		ruleConfig := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		if ruleConfig != nil && !ast.IsObjectLiteralExpression(ruleConfig) {
			ruleConfig = nil
		}
		// Later duplicate keys in an object literal and later env overrides overwrite earlier entries for the same pattern.
		byPattern.Set(key, matchingRouteRule{specificity, ruleConfig})
	}
	return true
}

type routeRuleLayer struct {
	expression *ast.Node
	unknown    bool
}

type ssrSetting string

const (
	ssrUnspecified ssrSetting = ""
	ssrUnknown     ssrSetting = "unknown"
	ssrEnabled     ssrSetting = "enabled"
	ssrDisabled    ssrSetting = "disabled"
	ssrInline      ssrSetting = "inline"
)

func routeRuleSsrSetting(layers []routeRuleLayer, routePath string, sourceFile *ast.SourceFile) ssrSetting {
	byPattern := jskit.NewMap[string, matchingRouteRule]()
	for _, layer := range layers {
		if layer.unknown {
			return ssrUnknown
		}
		if layer.expression == nil {
			continue
		}
		if !ast.IsObjectLiteralExpression(layer.expression) || !collectMatchingRouteRules(layer.expression, routePath, byPattern) {
			return ssrUnknown
		}
	}
	matches := byPattern.Values()
	jskit.SortStable(matches, func(left, right matchingRouteRule) int {
		return right.specificity - left.specificity
	})
	for _, match := range matches {
		if match.rule == nil {
			return ssrUnknown
		}
		ssr, unknown := propertyExpression(match.rule, "ssr", sourceFile)
		if unknown {
			return ssrUnknown
		}
		if ssr == nil {
			continue
		}
		switch ssr.Kind {
		case ast.KindFalseKeyword:
			return ssrDisabled
		case ast.KindTrueKeyword:
			return ssrEnabled
		default:
			return ssrUnknown
		}
	}
	return ssrUnspecified
}

func routeRuleLayers(config, envName *ast.Node, sourceFile *ast.SourceFile) []routeRuleLayer {
	environment := "production"
	if envName != nil && ast.IsStringLiteralLike(envName) {
		environment = envName.Text()
	}
	paths := [][]string{{"routeRules"}, {"$" + environment, "routeRules"}, {"$env", environment, "routeRules"}}
	layers := make([]routeRuleLayer, len(paths))
	for index, pathKeys := range paths {
		layers[index].expression, layers[index].unknown = nestedConfigExpression(config, pathKeys, sourceFile)
	}
	return layers
}

// True when server rendering is known to be off, unknown when the effective setting cannot be established.
func configDisablesSsr(context *rule.Context, configFile string, segments []string) (disabled, unknown bool) {
	setting := nuxtConfigValue(context, configFile, func(config *ast.Node, sourceFile *ast.SourceFile) ssrSetting {
		ssr, unknown := envOverrideExpression(config, []string{"ssr"}, sourceFile)
		if unknown {
			return ssrUnknown
		}
		if ssr != nil {
			if ssr.Kind == ast.KindFalseKeyword {
				return ssrDisabled
			}
			if ssr.Kind != ast.KindTrueKeyword {
				return ssrUnknown
			}
		}
		envName, unknown := propertyExpression(config, "envName", sourceFile)
		if unknown {
			return ssrUnknown
		}
		if segments == nil {
			return ssrEnabled
		}
		routePath := pageRoutePath(segments)
		return routeRuleSsrSetting(routeRuleLayers(config, envName, sourceFile), routePath, sourceFile)
	})
	return setting == ssrDisabled, setting == ssrUnknown
}
