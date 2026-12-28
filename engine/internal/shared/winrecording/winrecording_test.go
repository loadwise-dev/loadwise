package winrecording

import "testing"

func TestSlashed(t *testing.T) {
	for _, test := range []struct{ recorded, separator, want string }{
		{`Cannot find <dir>\@acme\config` + "\n" + `a \ b`, `\`, `Cannot find <dir>/@acme/config` + "\n" + `a \ b`},
		{`| <ROOT>\src\dir with space\a #1.ts`, `\`, `| <ROOT>/src/dir with space/a #1.ts`},
		{`{"file":"<project>\\a.json","code":"x\ny \\ z"}`, `\\`, `{"file":"<project>/a.json","code":"x\ny \\ z"}`},
		{`"<dir>\\a.json has problems:\n"`, `\\`, `"<dir>/a.json has problems:\n"`},
		{`<root>\a\tsconfig.json wp=[["a","<root>\\a"]]`, `\\`, `<root>\a\tsconfig.json wp=[["a","<root>/a"]]`},
	} {
		if got := slashed(test.recorded, test.separator); got != test.want {
			t.Errorf("slashed(%q, %q) = %q, want %q", test.recorded, test.separator, got, test.want)
		}
	}
}
