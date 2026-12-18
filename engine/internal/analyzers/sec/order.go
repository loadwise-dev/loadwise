package sec

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// The hooks of the security analyzer. lib/security/analyze.ts looks the checks up by syntax kind; each hook is one
// kind, and runs on every node of that kind during the single walk of the file (the source file itself included).
const (
	// HookSourceFile runs on the source file node, before its children.
	HookSourceFile rule.Hook = "sec.source-file"
	// HookCall runs on every call expression.
	HookCall rule.Hook = "sec.call"
	// HookNew runs on every new expression.
	HookNew rule.Hook = "sec.new"
	// HookPropertyAssignment runs on every property assignment (`key: value`).
	HookPropertyAssignment rule.Hook = "sec.property-assignment"
	// HookShorthandPropertyAssignment runs on every shorthand property assignment (`{ key }`).
	HookShorthandPropertyAssignment rule.Hook = "sec.shorthand-property-assignment"
	// HookTaggedTemplate runs on every tagged template expression.
	HookTaggedTemplate rule.Hook = "sec.tagged-template"
	// HookBinary runs on every binary expression, whatever its operator.
	HookBinary rule.Hook = "sec.binary"
	// HookStringLiteral runs on every string literal.
	HookStringLiteral rule.Hook = "sec.string-literal"
	// HookNoSubstitutionTemplate runs on every template literal without substitutions.
	HookNoSubstitutionTemplate rule.Hook = "sec.no-substitution-template"
	// HookTemplateHead runs on the first text part of every template expression.
	HookTemplateHead rule.Hook = "sec.template-head"
	// HookTemplateMiddle runs on every middle text part of a template expression.
	HookTemplateMiddle rule.Hook = "sec.template-middle"
	// HookTemplateTail runs on the last text part of every template expression.
	HookTemplateTail rule.Hook = "sec.template-tail"
	// HookPropertyAccess runs on every property access expression.
	HookPropertyAccess rule.Hook = "sec.property-access"
	// HookElementAccess runs on every element access expression.
	HookElementAccess rule.Hook = "sec.element-access"
	// HookImportSpecifier runs on every import specifier.
	HookImportSpecifier rule.Hook = "sec.import-specifier"
	// HookReturn runs on every return statement.
	HookReturn rule.Hook = "sec.return"
	// HookArrowFunction runs on every arrow function.
	HookArrowFunction rule.Hook = "sec.arrow-function"
	// HookJsxAttribute runs on every JSX attribute.
	HookJsxAttribute rule.Hook = "sec.jsx-attribute"
	// HookMethodDeclaration runs on every method declaration.
	HookMethodDeclaration rule.Hook = "sec.method-declaration"
)

// order lists the entry names of each hook in the order analyze.ts calls them. analyze.ts builds its table with
// checksByKind: for every module of registeredModules, in the order of that list, its checks of a kind are appended.
// So the order below is: pg-dynamic-query, scope/query-policy, scope/drizzle-policy, scope/kysely-policy,
// scope/orm-policies (knex, mikro-orm, mongodb, mongoose, sequelize, typeorm), injection, request-forgery,
// auth-crypto, exposure, phase5-rules. A name is the module path below lib/security, `#`, and the function the module
// index registers. The inline arrow functions of phase5-rules.ts are named `phase5-rules#checks.<kind>`: one entry per
// kind, which calls its functions in the order the arrow lists them. No check has a per-file guard in analyze.ts.
var order = map[rule.Hook][]string{
	HookSourceFile: {
		"auth-crypto/file-route-rate-limits#checkFileRoutes",
		"phase5-rules#checks.SourceFile",
	},
	HookCall: {
		"pg-dynamic-query#check",
		"scope/query-policy#checkQueryPolicy",
		"scope/drizzle-policy#checkDrizzleScope",
		"scope/kysely-policy#check",
		"scope/knex-policy#check",
		"scope/mikro-orm-policy#check",
		"scope/mongodb-policy#check",
		"scope/mongoose-policy#check",
		"scope/sequelize-policy#check",
		"scope/typeorm-policy#check",
		// injection
		"injection/sql#check",
		"injection/nosql#check",
		"injection/mysql-object-placeholder#check",
		"injection/prisma-operators#check",
		"injection/ldap#check",
		"injection/command#check",
		"injection/command#checkExecutable",
		"injection/code#checkCode",
		"injection/code#checkDeserialization",
		"injection/code#checkTemplate",
		"injection/regex#checkCall",
		"injection/redos#checkCall",
		"injection/escape-replace#checkEscapeReplace",
		"injection/xpath#check",
		// request-forgery
		"request-forgery/ssrf#checkRequestUrl",
		"request-forgery/path-traversal#checkFilePath",
		"request-forgery/zip-slip#checkArchiveWrite",
		"request-forgery/tar-preserve-paths#checkTarExtract",
		"request-forgery/open-redirect#checkRedirectCall",
		"request-forgery/upload-filename#checkDiskStorage",
		"request-forgery/upload-client-names#checkUploadWrite",
		// auth-crypto
		"auth-crypto/jwt#checkJwtDecode",
		"auth-crypto/jwt#checkJwtVerify",
		"auth-crypto/jwt#checkJwtSign",
		"auth-crypto/jwt#checkUnsecuredJwt",
		"auth-crypto/secrets#checkSigningKey",
		"auth-crypto/signature-verification#checkDiscardedSignatureVerification",
		"auth-crypto/hashing#checkWeakPasswordHash",
		"auth-crypto/weak-hash#checkWeakHash",
		"auth-crypto/hashing#checkBcryptCost",
		"auth-crypto/hashing-parameters#checkWeakHashParameters",
		"auth-crypto/random#checkMathRandom",
		"auth-crypto/random-libraries#checkPredictableIdLibrary",
		"auth-crypto/transport-and-ciphers#checkMysqlTls",
		"auth-crypto/node-ciphers#checkCipher",
		"auth-crypto/library-ciphers#checkLibraryCipher",
		"auth-crypto/plaintext-password#checkPlaintextPassword",
		"auth-crypto/rate-limits#checkCall",
		// exposure
		"exposure/cookies#checkCall",
		"exposure/cors#checkCall",
		"exposure/cors-frameworks#checkCall",
		"exposure/content-disposition#check",
		"exposure/error-responses#checkCall",
		"exposure/framework-error-responses#checkCall",
		"exposure/logging#check",
		"exposure/mass-assignment#checkCall",
		"exposure/prototype-pollution#checkCall",
		"exposure/reflected-xss#checkCall",
		"exposure/reflected-xss-frameworks#checkCall",
		"exposure/template-autoescape#check",
		"exposure/xml#check",
		"exposure/js-yaml#check",
		"exposure/password-response#checkCall",
		"exposure/graphql#checkCall",
		"exposure/url-secrets#checkCall",
		"exposure/webhook-verification#check",
		"exposure/frontend-security#checkCall",
		"exposure/backend-security-mastery#checkCall",
		"exposure/trust-boundary#checkCall",
		"exposure/storage-acl-libraries#check",
		"phase5-rules#checks.CallExpression",
	},
	HookNew: {
		"injection/code#checkCode",
		"injection/regex#checkCall",
		"request-forgery/tar-preserve-paths#checkTarUnpack",
		"request-forgery/upload-client-names#checkFormidableRename",
		"auth-crypto/transport-and-ciphers#checkTlsHostnameVerification",
		"auth-crypto/jwt#checkJwtStrategy",
		"exposure/error-responses#checkNew",
		"exposure/mass-assignment#checkNew",
		"exposure/template-autoescape#check",
		"exposure/validation-pipe#check",
		"exposure/graphql#checkServer",
		"exposure/cors-frameworks#checkResponseConstruction",
		"exposure/storage-acl-libraries#check",
		"exposure/reflected-xss-frameworks#checkNew",
		"phase5-rules#checks.NewExpression",
	},
	HookPropertyAssignment: {
		"injection/regex#checkRegexOperator",
		"auth-crypto/jwt#checkJwtNone",
		"auth-crypto/transport-and-ciphers#checkTlsProperty",
		"auth-crypto/mongodb-tls#checkMongoTlsOption",
		"exposure/cors#checkCorsProperty",
		"exposure/graphql#checkProperty",
		"exposure/graphql-error-options#checkProperty",
		"exposure/storage-acl#checkProperty",
		"exposure/frontend-security#checkProperty",
		"exposure/next-image-config#checkProperty",
		"exposure/client-env-config#checkConfigProperty",
	},
	HookShorthandPropertyAssignment: {
		"injection/regex#checkRegexOperator",
		"auth-crypto/jwt#checkJwtNone",
		"auth-crypto/transport-and-ciphers#checkTlsProperty",
		"auth-crypto/mongodb-tls#checkMongoTlsOption",
		"exposure/graphql-error-options#checkShorthand",
		"exposure/client-env-config#checkConfigProperty",
	},
	HookTaggedTemplate: {
		"injection/command-template#checkTemplate",
	},
	HookBinary: {
		"auth-crypto/comparison#checkSecretComparison",
		"auth-crypto/transport-and-ciphers#checkTlsAssignment",
		"auth-crypto/mongodb-tls#checkMongoTlsAssignment",
		"exposure/error-responses#checkAssignment",
		"exposure/prototype-pollution#checkAssignment",
		"exposure/reflected-xss#checkAssignment",
		"exposure/template-autoescape#checkAssignment",
		"exposure/frontend-security#checkAssignment",
		"exposure/trust-boundary#checkAssignment",
	},
	HookStringLiteral: {
		"auth-crypto/secrets#checkStringLiteral",
		"auth-crypto/mongodb-tls#checkMongoTlsUri",
	},
	HookNoSubstitutionTemplate: {
		"auth-crypto/secrets#checkStringLiteral",
		"auth-crypto/mongodb-tls#checkMongoTlsUri",
	},
	HookTemplateHead: {
		"auth-crypto/secrets#checkTemplateText",
		"auth-crypto/mongodb-tls#checkMongoTlsUri",
	},
	HookTemplateMiddle: {
		"auth-crypto/secrets#checkTemplateText",
		"auth-crypto/mongodb-tls#checkMongoTlsUri",
	},
	HookTemplateTail: {
		"auth-crypto/secrets#checkTemplateText",
		"auth-crypto/mongodb-tls#checkMongoTlsUri",
	},
	HookPropertyAccess: {
		"exposure/url-secrets#checkFieldAccess",
		"exposure/client-env#checkEnvRead",
	},
	HookElementAccess: {
		"exposure/url-secrets#checkFieldAccess",
		"exposure/client-env#checkEnvRead",
	},
	HookImportSpecifier: {
		"exposure/client-env#checkImportSpecifier",
	},
	HookReturn: {
		"request-forgery/open-redirect#checkNestRedirect",
		"exposure/framework-error-responses#checkReturn",
		"exposure/reflected-xss-frameworks#checkReturn",
	},
	HookArrowFunction: {
		"exposure/framework-error-responses#checkArrowBody",
	},
	HookJsxAttribute: {
		"exposure/frontend-security#checkJsxAttribute",
		"exposure/jsx-url#checkJsxUrlAttribute",
	},
	HookMethodDeclaration: {
		"exposure/graphql-error-options#checkMethod",
	},
}
