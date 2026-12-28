package tsconfig

import (
	"errors"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Cases of test/performance/go-config-directory.test.ts. The expected lists are ts.sys.readDirectory's.

// mapHost is a case-sensitive tree in memory; links maps a linked folder to its target.
type mapHost struct {
	files map[string]string
	links map[string]string
}

func (mapHost) CurrentDirectory() string        { return "/project" }
func (mapHost) UseCaseSensitiveFileNames() bool { return true }

func (host mapHost) Realpath(name string) string {
	segments := strings.Split(strings.TrimSuffix(name, "/"), "/")
	resolved := ""
	for _, segment := range segments[1:] {
		resolved += "/" + segment
		if target, ok := host.links[resolved]; ok {
			resolved = target
		}
	}
	return resolved
}

func (host mapHost) ReadFile(name string) (string, bool) {
	text, ok := host.files[host.Realpath(name)]
	return text, ok
}

func (host mapHost) FileExists(name string) bool {
	_, ok := host.ReadFile(name)
	return ok
}

func (host mapHost) DirectoryExists(name string) bool {
	_, err := host.ReadDir(name)
	return err == nil
}

func (host mapHost) ReadDir(name string) ([]DirEntry, error) {
	prefix := host.Realpath(name) + "/"
	kinds := map[string]EntryKind{}
	for file := range host.files {
		if rest, ok := strings.CutPrefix(file, prefix); ok {
			child, _, nested := strings.Cut(rest, "/")
			kinds[child] = EntryFile
			if nested {
				kinds[child] = EntryDirectory
			}
		}
	}
	for link := range host.links {
		if path.Dir(link)+"/" == prefix {
			kinds[path.Base(link)] = EntryLink
		}
	}
	if len(kinds) == 0 {
		return nil, errors.New("no such directory")
	}
	entries := []DirEntry{}
	for child, kind := range kinds {
		entries = append(entries, DirEntry{Name: child, Kind: kind})
	}
	slices.SortFunc(entries, func(left, right DirEntry) int { return strings.Compare(left.Name, right.Name) })
	return entries, nil
}

func tree(files map[string]string, links map[string]string) mapHost {
	host := mapHost{files: map[string]string{}, links: map[string]string{}}
	for file, text := range files {
		host.files["/project/"+file] = text
	}
	for link, target := range links {
		host.links["/project/"+link] = "/project/" + target
	}
	return host
}

func emptyFiles(names ...string) map[string]string {
	files := map[string]string{}
	for _, name := range names {
		files[name] = ""
	}
	return files
}

func assertFiles(t *testing.T, got []string, want ...string) {
	t.Helper()
	for index, file := range want {
		want[index] = "/project/" + file
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestReadDirectoryKeepsTypeScriptOrderCaseAndExclusions(t *testing.T) {
	host := tree(emptyFiles("src/Root.ts", "src/lib/Other.ts", "src/lib/deeper/Button.tsx", "src/lib/deeper/Side.vue",
		"src/generated/hidden.ts", "src/lib/ignored.js", "src/lib/Types.d.ts", "test/test.ts"), nil)
	assertFiles(t, readDirectory(host, "/project", []string{".tsx", ".ts", ".vue"}, []string{"src/generated"},
		[]string{"src/**/*.tsx", "src/**/*", "test/**/*.ts"}),
		"src/lib/deeper/Button.tsx", "src/Root.ts", "src/lib/Other.ts", "src/lib/Types.d.ts", "src/lib/deeper/Side.vue", "test/test.ts")
	assertFiles(t, readDirectory(host, "/project", []string{".ts"}, nil, nil),
		"src/Root.ts", "src/generated/hidden.ts", "src/lib/Other.ts", "src/lib/Types.d.ts", "test/test.ts")
}

func TestReadDirectoryVisitsLinkedFoldersOnceInTypeScriptOrder(t *testing.T) {
	host := tree(emptyFiles("src/lib/example.ts", "other/second.ts"),
		map[string]string{"alias": "src", "other/lib": "src/lib"})
	assertFiles(t, readDirectory(host, "/project", []string{".ts"}, []string{}, []string{"**/*"}),
		"alias/lib/example.ts", "other/second.ts")
}

func TestInheritedIncludeRootsKeepExtensionPriorityAndExclusions(t *testing.T) {
	files := emptyFiles("app/src/index.ts", "app/src/index.js", "app/src/other.js", "shared/nested/common.ts", "shared/ignored/skip.ts")
	files["app/tsconfig.json"] = `{"extends":"../base.json"}`
	files["base.json"] = `{"compilerOptions":{"allowJs":true},"include":["app/src/**/*","shared/**/*.ts"],"exclude":["shared/ignored"]}`
	parsed, err := Parse("/project/app/tsconfig.json", tree(files, nil))
	if err != nil {
		t.Fatal(err)
	}
	assertFiles(t, parsed.FileNames, "app/src/index.ts", "app/src/other.js", "shared/nested/common.ts")
}
