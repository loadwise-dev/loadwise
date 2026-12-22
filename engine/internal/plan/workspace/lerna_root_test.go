package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSiblingPackagesAreFoundFromALernaRootWithoutAPackageJSON(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"lerna.json":                `{"packages":["packages/*"]}`,
		"packages/lib/package.json": `{"name":"@acme/lib"}`,
		"packages/app/package.json": `{"name":"@acme/app"}`,
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	packages, err := PackagesAround(nil)(filepath.Join(root, "packages", "app"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, pair := range packages {
		found[pair[0]] = filepath.Base(pair[1])
	}
	if len(found) != 2 || found["@acme/lib"] != "lib" || found["@acme/app"] != "app" {
		t.Errorf("packages = %v, want @acme/lib and @acme/app", packages)
	}
}
