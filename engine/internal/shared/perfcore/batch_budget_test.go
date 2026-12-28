package perfcore

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRetainedBytesCountAgainstTheBatchBudget(t *testing.T) {
	sizes := map[string]int{"a/one.ts": 10, "a/two.ts": 10, "b/one.ts": 10}
	for _, testCase := range []struct {
		inputs          []string
		limit, retained int
		want            [][]string
	}{
		{[]string{"a/one.ts", "b/one.ts"}, 25, 15, [][]string{{"a/one.ts"}, {"b/one.ts"}}},
		{[]string{"a/one.ts", "a/two.ts", "b/one.ts"}, 80, 79, [][]string{{"a/one.ts", "a/two.ts"}, {"b/one.ts"}}},
	} {
		got := planBatches(batchPlanInput{
			inputs: testCase.inputs, limit: testCase.limit, retainedBytes: testCase.retained,
			sizeOf: func(file string) int { return sizes[file] }, packageOf: func(file string) string { return file[:1] },
		})
		if !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("retained %d: got %v, want %v", testCase.retained, got, testCase.want)
		}
	}
}

func TestTheNearestManifestDirectoryOwnsAFile(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "pkg", "src")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{root, filepath.Join(root, "pkg")} {
		if err := os.WriteFile(filepath.Join(directory, "package.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	find := PackageDirectoryFinder(func(file string) bool {
		_, err := os.Stat(file)
		return err == nil
	})
	for file, want := range map[string]string{
		filepath.Join(nested, "a.ts"): filepath.Join(root, "pkg"),
		filepath.Join(root, "top.ts"): root,
	} {
		if got := find(file); got != want {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
	}
}
