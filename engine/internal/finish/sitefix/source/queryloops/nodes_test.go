package queryloops

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestMentionsWholeIdentifiersOnly(t *testing.T) {
	cases := []struct {
		text, name string
		want       bool
	}{
		{"use(id)", "id", true},
		{"id", "id", true},
		{"idx + $id + my_id + id2", "id", false},
		{"ids.id", "id", true},
		{"aa a", "a", true},
		{"$$ + $", "$", true},
		{"éid", "id", true},
		{"", "id", false},
	}
	for _, test := range cases {
		if got := mentions(test.text, test.name); got != test.want {
			t.Errorf("mentions(%q, %q) = %v", test.text, test.name, got)
		}
	}
}

func TestTypeormInImportKeepsTheCommentOfTheLastImport(t *testing.T) {
	text := "import a from 'a'; // eslint-disable-line\nrun();\n"
	in := typeormIn(sitefix.NewFile("a.ts", "/a.ts", text, nil).Source)
	at := strings.Index(text, "\n")
	if in == nil || len(in.edits) != 1 || in.edits[0].Start != at || in.edits[0].NewText != "\nimport { In } from 'typeorm';" {
		t.Errorf("got %+v", in)
	}
}
