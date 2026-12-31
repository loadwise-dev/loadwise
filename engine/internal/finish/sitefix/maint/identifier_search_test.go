package maint

import (
	"hash/maphash"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIdentifierSearchRepeatedRunAfterCacheCollision(t *testing.T) {
	var first [recentRunSlots]string
	for index := 0; index <= recentRunSlots; index++ {
		name := "method_" + strconv.Itoa(index) + "_"
		slot := maphash.String(runHash, name) % recentRunSlots
		previous := first[slot]
		if previous == "" {
			first[slot] = name
			continue
		}
		project := &searchedProject{texts: map[string]string{
			"own":   previous + " " + name + " " + previous,
			"other": "different",
		}}
		search := &identifierSearch{}
		files := searchedFiles("own", "other")
		if used, failed := search.find(files, "/own", previous, project.text); used || failed {
			t.Fatalf("a duplicate or stale run counted as another file: used %v failed %v", used, failed)
		}
		for _, want := range []string{previous, name, "different"} {
			if used, failed := search.find(files, "/absent", want, project.text); !used || failed {
				t.Fatalf("lost %q across batches: used %v failed %v", want, used, failed)
			}
		}
		return
	}
	t.Fatal("more distinct names than slots must collide")
}

// searchedProject answers reads from a map; a file without an entry cannot be read.
type searchedProject struct {
	texts map[string]string
	mutex sync.Mutex
	read  []string
}

func (project *searchedProject) text(entry applicationFile) (string, bool) {
	project.mutex.Lock()
	defer project.mutex.Unlock()
	project.read = append(project.read, entry.file)
	text, ok := project.texts[entry.file]
	return text, ok
}

func searchedFiles(names ...string) []applicationFile {
	files := make([]applicationFile, len(names))
	for index, name := range names {
		files[index] = applicationFile{file: name, absolute: "/" + name}
	}
	return files
}

// searchEveryFile is the search identifierSearch replaces.
func searchEveryFile(files []applicationFile, current string, name string, texts map[string]string) (used bool, failed bool) {
	for _, entry := range files {
		if entry.absolute == current {
			continue
		}
		text, ok := texts[entry.file]
		if !ok {
			return false, true
		}
		if strings.Contains(text, name) {
			return true, false
		}
	}
	return false, false
}

func TestIdentifierSearchFindsPartOfALongerName(t *testing.T) {
	files := searchedFiles("own", "other")
	project := &searchedProject{texts: map[string]string{"own": "load()", "other": "this.reloadAll()"}}
	search := &identifierSearch{}
	for _, name := range []string{"load", "reload", "All", "reloadAll"} {
		if used, failed := search.find(files, "/own", name, project.text); !used || failed {
			t.Fatalf("%q: used %v failed %v", name, used, failed)
		}
	}
	if used, failed := search.find(files, "/own", "loadAll_", project.text); used || failed {
		t.Fatalf("absent name: used %v failed %v", used, failed)
	}
}

func TestIdentifierSearchLeavesOutTheCurrentFile(t *testing.T) {
	files := searchedFiles("own", "other")
	project := &searchedProject{texts: map[string]string{"own": "secretName helper", "other": "helper"}}
	search := &identifierSearch{}
	if used, _ := search.find(files, "/own", "secret", project.text); used {
		t.Fatal("a name only the current file holds is not used outside it")
	}
	if used, _ := search.find(files, "/other", "secret", project.text); !used {
		t.Fatal("the same name is used outside another file")
	}
}

func TestIdentifierSearchFailsOnAnUnreadableFileBeforeTheFirstMatch(t *testing.T) {
	files := searchedFiles("early", "broken", "late")
	project := &searchedProject{texts: map[string]string{"early": "first", "late": "second"}}
	search := &identifierSearch{}
	if used, failed := search.find(files, "/own", "first", project.text); !used || failed {
		t.Fatalf("match before the unreadable file: used %v failed %v", used, failed)
	}
	if !slices.Equal(project.read, []string{"early"}) {
		t.Fatalf("read past the first match: %v", project.read)
	}
	if used, failed := search.find(files, "/own", "second", project.text); used || !failed {
		t.Fatalf("match after the unreadable file: used %v failed %v", used, failed)
	}
	if used, failed := search.find(files, "/broken", "second", project.text); !used || failed {
		t.Fatalf("the current file may be unreadable: used %v failed %v", used, failed)
	}
	if used, failed := search.find(files, "/own", "second", project.text); used || !failed {
		t.Fatalf("indexed files after the unreadable one must not count: used %v failed %v", used, failed)
	}
}

func TestIdentifierSearchMatchesSearchingEveryFile(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	fragments := []string{"a", "b", "ab", "A", "_", "$", "é", "😀", " ", ".", "\n", "(", "1"}
	compose := func(length int) string {
		var text strings.Builder
		for range length {
			text.WriteString(fragments[random.IntN(len(fragments))])
		}
		return text.String()
	}
	for range 3000 {
		files := searchedFiles("f0", "f1", "f2", "f3")
		texts := map[string]string{}
		for _, entry := range files {
			if random.IntN(8) != 0 {
				texts[entry.file] = compose(random.IntN(12))
			}
		}
		project := &searchedProject{texts: texts}
		search := &identifierSearch{}
		for range 12 {
			current := files[random.IntN(len(files))].absolute
			name := ""
			for !canUseIndex(name) {
				name = compose(1 + random.IntN(3))
			}
			used, failed := search.find(files, current, name, project.text)
			wantUsed, wantFailed := searchEveryFile(files, current, name, texts)
			if used != wantUsed || failed != wantFailed {
				t.Fatalf("name %q current %s texts %q: used %v failed %v, want %v %v", name, current, texts, used, failed, wantUsed, wantFailed)
			}
		}
	}
}

// The names no file holds are what the search costs: every file is read for them, which must not happen one by one.
func TestIdentifierSearchReadsLaterFilesTogether(t *testing.T) {
	previous := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(previous)
	names := make([]string, 64)
	for index := range names {
		names[index] = "f" + strconv.Itoa(index)
	}
	var reading, most atomic.Int64
	search := &identifierSearch{}
	used, failed := search.find(searchedFiles(names...), "/f0", "absent", func(applicationFile) (string, bool) {
		for now := reading.Add(1); ; {
			seen := most.Load()
			if now <= seen || most.CompareAndSwap(seen, now) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		reading.Add(-1)
		return "other", true
	})
	if used || failed || most.Load() < 2 {
		t.Fatalf("used %v failed %v, %d files read together", used, failed, most.Load())
	}
}

func TestMethodFilterPreservesSubstringAndUnknownQueries(t *testing.T) {
	files := searchedFiles("own", "other", "broken")
	project := &searchedProject{texts: map[string]string{"own": "abc_Method", "other": "xxMethodWithPrefix relévé $bar_command"}}
	search := identifierSearch{filter: newMethodFilter([]string{"Method", "relé", "_command", "absent"})}
	for _, name := range []string{"Method", "relé", "_command", "absent", "abc", "xxMethodWithPrefix"} {
		got, failed := search.find(files, "/own", name, project.text)
		want, wantFailed := searchEveryFile(files, "/own", name, project.texts)
		if got != want || failed != wantFailed {
			t.Fatalf("%s: got %v %v, want %v %v", name, got, failed, want, wantFailed)
		}
	}
}

// The filter moves through a text in steps longer than a character, which must not step over a name.
func TestMethodFilterFindsEveryName(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	fragments := []string{"load", "Page", "ab", "a", "_", "é", " ", ".", "\n", "loadPage", "xPageload", "babab"}
	compose := func(length int) string {
		var text strings.Builder
		for range length {
			text.WriteString(fragments[random.IntN(len(fragments))])
		}
		return text.String()
	}
	for range 2000 {
		names := []string{"loadPage", "Pageab", "babab_", "loadé", "Page"}[:1+random.IntN(5)]
		files := searchedFiles("f0", "f1", "f2")
		texts := map[string]string{"f0": compose(random.IntN(20)), "f1": compose(random.IntN(20)), "f2": compose(random.IntN(20))}
		project := &searchedProject{texts: texts}
		search := &identifierSearch{filter: newMethodFilter(names)}
		for _, name := range names {
			current := files[random.IntN(len(files))].absolute
			used, failed := search.find(files, current, name, project.text)
			wantUsed, wantFailed := searchEveryFile(files, current, name, texts)
			if used != wantUsed || failed != wantFailed {
				t.Fatalf("names %q, %q outside %s in %q: used %v failed %v", names, name, current, texts, used, failed)
			}
		}
	}
}

func BenchmarkMethodFilter(b *testing.B) {
	files := make([]applicationFile, 512)
	texts := map[string]string{}
	for index := range files {
		name := strconv.Itoa(index)
		files[index] = applicationFile{file: name, absolute: "/" + name}
		texts[name] = strings.Repeat("const value = readProperty(input.id); SomeObject.method"+name+"(value);\n", 120)
	}
	read := func(file applicationFile) (string, bool) { return texts[file.file], true }
	names := []string{"getPendingItems", "findActivePage", "checkProject", "extractDetails", "saveResponse"}
	for _, mode := range []string{"all", "filtered"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var search identifierSearch
				if mode == "filtered" {
					search.filter = newMethodFilter(names)
				}
				for _, name := range names {
					search.find(files, "/own", name, read)
				}
			}
		})
	}
}
