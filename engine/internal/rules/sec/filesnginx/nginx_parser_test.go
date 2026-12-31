package filesnginx

import (
	"slices"
	"testing"
)

func TestNginxQuotedPunctuationAndLineComments(t *testing.T) {
	const source = "server { # heading\n  # ignored; }\n  set $label \"first; # second\"; # trailing\n  root /site;\n}"
	root := parseNginx(source)
	if len(root.children) != 1 || root.children[0].name != "server" {
		t.Fatal("expected one server block")
	}
	children := root.children[0].children
	if len(children) != 2 {
		t.Fatalf("got %d directives, want two", len(children))
	}
	if children[0].name != "set" || !slices.Equal(children[0].args, []string{"$label", "first; # second"}) {
		t.Fatalf("quoted directive: %v", children[0])
	}
	if children[1].name != "root" || children[1].line != 4 || children[1].column != 3 {
		t.Fatalf("directive following a comment: %v", children[1])
	}
}
