// Port of lib/security/auth-crypto/index.ts.
// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
package secexposureunit

import (
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptocomparison"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptosecrets"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgeryupload"
)

// authCryptoModule is `import * as authCrypto` of analyze.ts: the `checks` table of auth-crypto/index.ts.
func authCryptoModule() model.SecurityCheckModule {
	table := newCheckTable()
	table.add("SourceFile", requestforgeryupload.CheckFileRoutes)
	table.add("CallExpression",
		authcryptocomparison.CheckJwtDecode,
		authcryptocomparison.CheckJwtVerify,
		authcryptocomparison.CheckJwtSign,
		authcryptocomparison.CheckUnsecuredJwt,
		authcryptosecrets.CheckSigningKey,
		authcryptosecrets.CheckDiscardedSignatureVerification,
		authcryptocomparison.CheckWeakPasswordHash,
		authcryptosecrets.CheckWeakHash,
		authcryptocomparison.CheckBcryptCost,
		authcryptocomparison.CheckWeakHashParameters,
		authcryptoplaintext.CheckMathRandom,
		authcryptoplaintext.CheckPredictableIdLibrary,
		authcryptosecrets.CheckMysqlTls,
		authcryptocomparison.CheckCipher,
		authcryptocomparison.CheckLibraryCipher,
		authcryptoplaintext.CheckPlaintextPassword,
		authcryptoplaintext.RateLimitsCheckCall,
	)
	table.add("NewExpression", authcryptosecrets.CheckTlsHostnameVerification, authcryptocomparison.CheckJwtStrategy)
	table.add("PropertyAssignment", authcryptocomparison.CheckJwtNone, authcryptosecrets.CheckTlsProperty, CheckMongoTlsOption)
	table.add("ShorthandPropertyAssignment", authcryptocomparison.CheckJwtNone, authcryptosecrets.CheckTlsProperty, CheckMongoTlsOption)
	table.add("BinaryExpression", authcryptocomparison.CheckSecretComparison, authcryptosecrets.CheckTlsAssignment, CheckMongoTlsAssignment)
	table.add("StringLiteral", authcryptosecrets.CheckStringLiteral, CheckMongoTlsUri)
	table.add("NoSubstitutionTemplateLiteral", authcryptosecrets.CheckStringLiteral, CheckMongoTlsUri)
	table.add("TemplateHead", authcryptosecrets.CheckTemplateText, CheckMongoTlsUri)
	table.add("TemplateMiddle", authcryptosecrets.CheckTemplateText, CheckMongoTlsUri)
	table.add("TemplateTail", authcryptosecrets.CheckTemplateText, CheckMongoTlsUri)
	return table.module()
}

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
