package collectionslist

import "testing"

func TestLibraryQueryNames(t *testing.T) {
	for _, name := range []string{"then", "find", "findOneOrFail", "countDocuments", "executeTakeFirst", "withGraphJoined", "resultSize", "aggregate"} {
		if !LIBRARY_QUERY_NAMES[name] {
			t.Errorf("%q missing from LIBRARY_QUERY_NAMES", name)
		}
	}
	if LIBRARY_QUERY_NAMES["map"] {
		t.Errorf("unexpected name in LIBRARY_QUERY_NAMES")
	}
}

func TestBufferedMessage(t *testing.T) {
	got := bufferedMessage("text()", "advice.")
	want := "`text()` buffers the whole download in memory only to write it out again. Stream it: advice."
	if got != want {
		t.Errorf("bufferedMessage = %q, want %q", got, want)
	}
}

func TestMikroOrmPackagePattern(t *testing.T) {
	for text, want := range map[string]bool{
		"@mikro-orm/core":                 true,
		"@mikro-orm/":                     false,
		"@medusajs/framework/mikro-orm":   true,
		"@medusajs/framework/mikro-orm/x": true,
		"@medusajs/framework/mikro-orm-x": false,
		"mikro-orm":                       false,
	} {
		if got := mikroOrmPackage.Test(text); got != want {
			t.Errorf("mikroOrmPackage.Test(%q) = %v, want %v", text, got, want)
		}
	}
}
