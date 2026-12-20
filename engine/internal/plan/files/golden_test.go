package files

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

// maintCapture is the part of a captured maint engine request that carries Node's inventory.
type maintCapture struct {
	Argv    []string `json:"argv"`
	Request struct {
		Scans []struct {
			Kind    string `json:"kind"`
			Payload struct {
				Root                 string        `json:"root"`
				Inventory            []string      `json:"inventory"`
				InventorySkips       []SkippedFile `json:"inventorySkips"`
				InventorySkippedLink bool          `json:"inventorySkippedLink"`
				Policy               struct {
					Exclude         []string        `json:"exclude"`
					Ignored         map[string]bool `json:"ignored"`
					IgnoredSubtrees map[string]bool `json:"ignoredSubtrees"`
				} `json:"policy"`
			} `json:"payload"`
		} `json:"scans"`
	} `json:"request"`
}

var requestFile = regexp.MustCompile(`-\d+\.json$`)

func goldenDirs(t testing.TB) (string, string) {
	golden, corpus := os.Getenv("LOADWISE_PLAN_GOLDEN_DIR"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if golden == "" || corpus == "" {
		t.Skip("set LOADWISE_PLAN_GOLDEN_DIR and LOADWISE_PLAN_CORPUS_DIR to compare with the captured corpus")
	}
	return golden, corpus
}

// maintCaptures returns the maint requests captured for one repository and mode.
func maintCaptures(t testing.TB, requests string) []maintCapture {
	names, err := os.ReadDir(requests)
	if err != nil {
		return nil
	}
	captures := []maintCapture{}
	for _, name := range names {
		if !requestFile.MatchString(name.Name()) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(requests, name.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var capture maintCapture
		if err := json.Unmarshal(text, &capture); err != nil {
			t.Fatalf("%s: %v", name.Name(), err)
		}
		if len(capture.Argv) > 0 && capture.Argv[0] == "maint" && len(capture.Request.Scans) == 1 && capture.Request.Scans[0].Kind == "maint" {
			captures = append(captures, capture)
		}
	}
	return captures
}

func TestCorpusInventory(t *testing.T) {
	golden, corpus := goldenDirs(t)
	repositories, err := os.ReadDir(golden)
	if err != nil {
		t.Fatal(err)
	}
	for _, repository := range repositories {
		for _, mode := range []string{"default", "all"} {
			captures := maintCaptures(t, filepath.Join(golden, repository.Name(), mode, "requests"))
			if len(captures) == 0 {
				continue
			}
			t.Run(repository.Name()+"/"+mode, func(t *testing.T) {
				for _, capture := range captures {
					payload := capture.Request.Scans[0].Payload
					root := payload.Root
					if _, err := os.Stat(root); err != nil {
						root = filepath.Join(corpus, filepath.Base(root))
					}
					options := Options{Exclude: payload.Policy.Exclude, Coverage: &Coverage{}}
					if payload.Policy.Ignored != nil || payload.Policy.IgnoredSubtrees != nil {
						options.IsIgnored = func(file string, subtree bool) bool {
							if subtree {
								return payload.Policy.IgnoredSubtrees[file]
							}
							return payload.Policy.Ignored[file]
						}
					}
					started := time.Now()
					files, err := List(root, options)
					if err != nil {
						t.Fatal(err)
					}
					elapsed := time.Since(started)
					if !slices.Equal(files, payload.Inventory) {
						reportDifference(t, files, payload.Inventory)
					}
					skips := options.Coverage.SkippedFiles
					if len(skips) != 0 || len(payload.InventorySkips) != 0 {
						if !slices.Equal(skips, payload.InventorySkips) {
							t.Errorf("skips = %v, Node %v", skips, payload.InventorySkips)
						}
					}
					if options.Coverage.SkippedLink != payload.InventorySkippedLink {
						t.Errorf("skippedLink = %v, Node %v", options.Coverage.SkippedLink, payload.InventorySkippedLink)
					}
					t.Logf("%d files, skippedLink %v, %d skips, %v", len(files), options.Coverage.SkippedLink, len(skips), elapsed)
				}
			})
		}
	}
}

// TestCorpusNativeListing checks the native untracked walk against Git's own listing in every corpus checkout.
func TestCorpusNativeListing(t *testing.T) {
	_, corpus := goldenDirs(t)
	repositories, err := os.ReadDir(corpus)
	if err != nil {
		t.Fatal(err)
	}
	for _, repository := range repositories {
		if !repository.IsDir() {
			continue
		}
		t.Run(repository.Name(), func(t *testing.T) {
			compareWithGit(t, filepath.Join(corpus, repository.Name()))
		})
	}
}

// compareWithGit asserts the native listing of directory has Git's entries and links, unless it defers to Git.
func compareWithGit(t *testing.T, directory string) {
	t.Helper()
	started := time.Now()
	native, ok := nativeListing(directory, NewWorkingTree())
	nativeTime := time.Since(started)
	started = time.Now()
	git := runGit(directory, listingArguments, listingBuffer)
	gitTime := time.Since(started)
	if !ok {
		t.Logf("native listing deferred to Git (%v)", gitTime)
		return
	}
	if native.status != git.status {
		t.Fatalf("status %d, Git %d: %s", native.status, git.status, git.stderr)
	}
	nativeEntries, nativeLinks, _ := workingTreeEntries(native.stdout)
	gitEntries, gitLinks, _ := workingTreeEntries(git.stdout)
	slices.Sort(nativeEntries)
	slices.Sort(gitEntries)
	if !slices.Equal(nativeEntries, gitEntries) {
		reportDifference(t, nativeEntries, gitEntries)
	}
	if len(nativeLinks) != len(gitLinks) {
		t.Errorf("%d links, Git %d", len(nativeLinks), len(gitLinks))
	}
	if native.stdout != git.stdout {
		t.Errorf("listing differs from Git's byte for byte (%d bytes, Git %d)", len(native.stdout), len(git.stdout))
	}
	t.Logf("%d entries; native %v, Git %v", len(gitEntries), nativeTime, gitTime)
}

func reportDifference(t *testing.T, got, want []string) {
	t.Helper()
	gotSet, wantSet := map[string]bool{}, map[string]bool{}
	for _, file := range got {
		gotSet[file] = true
	}
	for _, file := range want {
		wantSet[file] = true
	}
	extra, absent := []string{}, []string{}
	for _, file := range got {
		if !wantSet[file] {
			extra = append(extra, file)
		}
	}
	for _, file := range want {
		if !gotSet[file] {
			absent = append(absent, file)
		}
	}
	t.Errorf("inventory differs: %d files, Node %d; extra %v; missing %v", len(got), len(want), head(extra), head(absent))
}

func head(values []string) []string {
	return values[:min(len(values), 10)]
}

// BenchmarkListTwenty lists the Twenty checkout with a fresh cache each time.
func BenchmarkListTwenty(b *testing.B) {
	_, corpus := goldenDirs(b)
	root := filepath.Join(corpus, "twenty")
	for b.Loop() {
		if _, err := List(root, Options{Coverage: &Coverage{}}); err != nil {
			b.Fatal(err)
		}
	}
}
