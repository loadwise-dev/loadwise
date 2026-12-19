// Port of lib/security/request-forgery/rule-ids.ts.
package secmisc

// RuleIdsDefault2 lists the entries in insertion order (`default` of request-forgery/rule-ids.ts).
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var RuleIdsDefault2 = []RuleNeeds{
	{"open-redirect", "import"},
	{"path-traversal", "import"},
	{"ssrf-request-url", "import"},
	{"upload-client-filename", "import"},
	{"zip-slip-extraction", "import"},
}
