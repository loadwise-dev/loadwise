// Port of lib/security/exposure/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
)

// The checks of the files this unit owns run through the entries below; the other checks of the table are registered by
// the units that own their files.
func init() {
	const (
		corsRule         = "cors-credentials-any-origin"
		corsOriginRule   = "cors-origin-regex-unanchored"
		stackRule        = "error-stack-in-response"
		databaseRule     = "database-error-in-response"
		reflectedXssRule = "reflected-xss-response"
	)
	registerCheck(sec.HookCall, "exposure/cors-frameworks#checkCall", CorsFrameworksCheckCall, corsRule, corsOriginRule)
	registerCheck(sec.HookCall, "exposure/framework-error-responses#checkCall", FrameworkErrorResponsesCheckCall, stackRule, databaseRule)
	registerCheck(sec.HookCall, "exposure/reflected-xss-frameworks#checkCall", ReflectedXssFrameworksCheckCall, reflectedXssRule)
	registerCheck(sec.HookNew, "exposure/cors-frameworks#checkResponseConstruction", CheckResponseConstruction, corsRule)
	registerCheck(sec.HookNew, "exposure/reflected-xss-frameworks#checkNew", CheckNew, reflectedXssRule)
	registerCheck(sec.HookReturn, "exposure/framework-error-responses#checkReturn", FrameworkErrorResponsesCheckReturn, stackRule, databaseRule)
	registerCheck(sec.HookReturn, "exposure/reflected-xss-frameworks#checkReturn", ReflectedXssFrameworksCheckReturn, reflectedXssRule)
	registerCheck(sec.HookArrowFunction, "exposure/framework-error-responses#checkArrowBody", CheckArrowBody, stackRule, databaseRule)
}
