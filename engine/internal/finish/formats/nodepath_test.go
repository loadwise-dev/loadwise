package formats

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

type pathVector struct {
	Op     string   `json:"op"`
	Args   []string `json:"args"`
	Result any      `json:"result"`
}

// TestNodePathMatchesNode compares nodePath with answers Node's path.win32 and path.posix gave (testdata/nodepath.json.gz,
// written by the formats worker's gen-nodepath.mjs; win32 relative paths resolve against the recorded cwd).
func TestNodePathMatchesNode(t *testing.T) {
	file, err := os.Open("testdata/nodepath.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cwd   string       `json:"cwd"`
		Win32 []pathVector `json:"win32"`
		Posix []pathVector `json:"posix"`
	}
	if err := json.NewDecoder(reader).Decode(&vectors); err != nil {
		t.Fatal(err)
	}
	for _, flavor := range []struct {
		path    nodePath
		vectors []pathVector
	}{
		{nodePath{windows: true, cwd: vectors.Cwd}, vectors.Win32},
		{nodePath{windows: false, cwd: "/cwd"}, vectors.Posix},
	} {
		failures := 0
		for _, vector := range flavor.vectors {
			var got any
			switch vector.Op {
			case "normalize":
				got = flavor.path.normalize(vector.Args[0])
			case "dirname":
				got = flavor.path.dirname(vector.Args[0])
			case "basename":
				got = flavor.path.basename(vector.Args[0])
			case "isAbsolute":
				got = flavor.path.isAbsolute(vector.Args[0])
			case "parse":
				got = flavor.path.root(vector.Args[0])
			case "resolve":
				got = flavor.path.resolve(vector.Args...)
			case "join":
				got = flavor.path.join(vector.Args...)
			case "relative":
				got = flavor.path.relative(vector.Args[0], vector.Args[1])
			}
			if fmt.Sprint(got) != fmt.Sprint(vector.Result) {
				failures++
				if failures <= 20 {
					t.Errorf("windows=%v %s(%q) = %q, Node gives %q", flavor.path.windows, vector.Op, vector.Args, got, vector.Result)
				}
			}
		}
		if failures > 0 {
			t.Errorf("windows=%v: %d of %d vectors differ", flavor.path.windows, failures, len(flavor.vectors))
		}
	}
}
