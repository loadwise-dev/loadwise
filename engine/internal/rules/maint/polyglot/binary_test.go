package polyglot

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchersBinaryFolderServesAPackageWithoutNodeModules(t *testing.T) {
	packageRoot, unpacked := t.TempDir(), t.TempDir()
	binary := filepath.Join(unpacked, binaryFileName())
	writeFile(t, binary)

	t.Setenv(binaryDirectoryVariable, unpacked)
	if found := resolveAstGrepBinary(packageRoot); found != binary {
		t.Errorf("found %q, want %q", found, binary)
	}
	// A folder inside a zip archive does not exist on disk.
	t.Setenv(binaryDirectoryVariable, filepath.Join(packageRoot, "ast-grep.zip", "node_modules"))
	if found := resolveAstGrepBinary(packageRoot); found != "" {
		t.Errorf("found %q in a folder that is not on disk", found)
	}
	t.Setenv(binaryDirectoryVariable, "")
	t.Chdir(unpacked)
	if found := resolveAstGrepBinary(packageRoot); found != "" {
		t.Errorf("found %q in the working directory", found)
	}
}

func TestInstalledBinaryComesBeforeTheLaunchersFolder(t *testing.T) {
	packageRoot, unpacked := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(unpacked, binaryFileName()))
	cli := filepath.Join(packageRoot, "node_modules", "@ast-grep", "cli")
	writeFile(t, filepath.Join(cli, "package.json"))
	platform := filepath.Join(packageRoot, "node_modules", filepath.FromSlash(platformPackage()))
	writeFile(t, filepath.Join(platform, "package.json"))
	writeFile(t, filepath.Join(platform, binaryFileName()))

	t.Setenv(binaryDirectoryVariable, unpacked)
	if found := resolveAstGrepBinary(packageRoot); filepath.Dir(found) == unpacked || found == "" {
		t.Errorf("found %q, want the binary under node_modules", found)
	}
}
