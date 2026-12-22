// Port of lib/security/auth-crypto/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// The checks of auth-crypto/mongodb-tls.ts, which this unit owns, run through the entries below; the other checks of
// the table are registered by the units that own their files.
func init() {
	const tlsRule = "tls-verification-disabled"
	registerCheck(sec.HookPropertyAssignment, "auth-crypto/mongodb-tls#checkMongoTlsOption", CheckMongoTlsOption, tlsRule)
	registerCheck(sec.HookShorthandPropertyAssignment, "auth-crypto/mongodb-tls#checkMongoTlsOption", CheckMongoTlsOption, tlsRule)
	registerCheck(sec.HookBinary, "auth-crypto/mongodb-tls#checkMongoTlsAssignment", CheckMongoTlsAssignment, tlsRule)
	for _, hook := range []rule.Hook{
		sec.HookStringLiteral, sec.HookNoSubstitutionTemplate, sec.HookTemplateHead, sec.HookTemplateMiddle, sec.HookTemplateTail,
	} {
		registerCheck(hook, "auth-crypto/mongodb-tls#checkMongoTlsUri", CheckMongoTlsUri, tlsRule)
	}
}
