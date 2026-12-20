package schemadrizzle

import "testing"

func TestPluralize(t *testing.T) {
	cases := map[string]string{
		"User": "Users", "Category": "Categories", "Day": "Days", "Box": "Boxes", "Bus": "Buses",
		"Match": "Matches", "Dish": "Dishes", "QUIZ": "QUIZes", "Y": "Ys", "KEY": "KEYs", "CITY": "CITies",
	}
	for input, want := range cases {
		if got := pluralize(input); got != want {
			t.Errorf("pluralize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCollectionName(t *testing.T) {
	cases := map[string]string{
		"AuditLog": "auditlogs", "Category": "categories", "Day": "days", "Box": "boxes", "Class": "classes", "Y": "ys",
	}
	for input, want := range cases {
		if got := collectionName(input); got != want {
			t.Errorf("collectionName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestTypeormSnakeCase(t *testing.T) {
	cases := map[string]string{
		"UserAccount": "user_account", "HTTPServer": "http_server", "user2Name": "user2_name", "ABC": "abc", "": "",
	}
	for input, want := range cases {
		if got := typeormSnakeCase(input); got != want {
			t.Errorf("typeormSnakeCase(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIndexGroupsKeepUnnamedIndexesApart(t *testing.T) {
	groups := newIndexGroups()
	first := groups.keyFor("", false)
	second := groups.keyFor("", false)
	named := groups.keyFor("", true)
	if first == second || first == named || second == named {
		t.Fatalf("keys must differ: %v %v %v", first, second, named)
	}
	indexKey := groups.keyFor("idx", true)
	if groups.keyFor("idx", true) != indexKey {
		t.Fatal("one name must be one key")
	}
}
