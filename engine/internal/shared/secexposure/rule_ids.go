// Port of lib/security/exposure/rule-ids.ts.
package secexposure

// RuleNeeds is one entry of the rule id -> { needs } table: the weakest recognition the rule accepts ('syntax',
// 'import' or 'types'; see bindings.cjs).
type RuleNeeds struct {
	RuleID string
	Needs  string
}

// Default lists the entries in insertion order.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var Default = []RuleNeeds{
	{"angular-bypass-security-trust", "types"},
	{"client-env-secret-exposed", "syntax"},
	{"cookie-missing-security-flags", "import"},
	{"cors-credentials-any-origin", "import"},
	{"cors-origin-regex-unanchored", "import"},
	{"database-error-in-response", "syntax"},
	{"dom-xss-sink", "syntax"},
	{"error-stack-in-response", "syntax"},
	{"express-missing-helmet", "types"},
	{"frontend-storage-secret-token", "syntax"},
	{"graphql-introspection-enabled", "syntax"},
	{"graphql-query-depth-unbounded", "syntax"},
	{"js-yaml-unsafe-schema", "import"},
	{"jsx-javascript-url", "syntax"},
	{"mass-assignment", "types"},
	{"nest-validation-without-whitelist", "import"},
	{"next-image-any-remote-host", "syntax"},
	{"password-hash-in-response", "types"},
	{"postmessage-missing-origin-check", "syntax"},
	{"prototype-pollution", "import"},
	{"raw-content-disposition-filename", "import"},
	{"react-dangerously-set-inner-html", "syntax"},
	{"reflected-xss-response", "syntax"},
	{"secret-in-log", "syntax"},
	{"secret-in-url-query", "syntax"},
	{"storage-object-public-acl", "syntax"},
	{"template-autoescape-disabled", "import"},
	{"trust-boundary-violation", "syntax"},
	{"vue-v-html-unsanitized", "syntax"},
	{"webhook-body-without-verification", "import"},
	{"xml-external-entities", "import"},
}
