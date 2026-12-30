package template

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// ResolveRole selects the first supported role in an HTML fallback list (WAI-ARIA §4.1).
// Only a wholly unrecognized list supplies a token to the invalid-ARIA diagnostic.
func ResolveRole(attribute *MarkupAttribute) (role, invalid string) {
	if attribute == nil || attribute.Value.Kind != MarkupValueStatic {
		return "", ""
	}
	for token := range strings.FieldsFuncSeq(attribute.Value.Text, isHTMLSpace) {
		if invalid == "" {
			invalid = token
		}
		// HTML role names are ASCII case-insensitive. A Unicode lookalike is a different token.
		if jskit.IsASCII(token) {
			name := strings.ToLower(token)
			if ValidRoleNames.Has(name) {
				return name, ""
			}
		}
	}
	return "", invalid
}

func isHTMLSpace(character rune) bool {
	return character == ' ' || character == '\t' || character == '\n' || character == '\f' || character == '\r'
}

// ExplicitRole returns the first recognized static role, leaving native semantics to the caller.
func ExplicitRole(element *MarkupElement) string {
	role, _ := ResolveRole(AttributeNamed(element, "role"))
	return role
}
