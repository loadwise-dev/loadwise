package template

import "strings"

// polymerBoundAttribute reads Polymer's attribute binding `name$="[[value]]"`, which sets the attribute `name`. The `$`
// is stripped only when the value holds a binding, so any other name ending in `$` is read as written. Only text
// alternatives are read this way: a bound role, type, muted or hidden can be empty or false, which removes the
// attribute, and reading it as present would drop findings on such markup.
func polymerBoundAttribute(name string, rawValue string) (string, bool) {
	attribute, suffixed := strings.CutSuffix(name, "$")
	describes := attribute == "alt" || strings.HasPrefix(attribute, "aria-") && attribute != "aria-hidden"
	if !suffixed || !describes ||
		!strings.Contains(rawValue, "[[") && !strings.Contains(rawValue, "{{") {
		return "", false
	}
	return attribute, true
}
