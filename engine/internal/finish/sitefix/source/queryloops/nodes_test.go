package queryloops

import "testing"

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
