package engine

import (
	"bytes"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDiskReadMatchesOSReadFile(t *testing.T) {
	directory := t.TempDir()
	for _, size := range []int{0, 1, 511, 512, 513, 4096, 65536 + 3} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			name := fmt.Sprintf("file-%d.ts", size)
			want := bytes.Repeat([]byte("a\x00\xff"), size/3+1)[:size]
			if err := os.WriteFile(filepath.Join(directory, name), want, 0o600); err != nil {
				t.Fatal(err)
			}
			read := &diskRead{FS: os.DirFS(directory)}
			got, err := read.ReadFile(name)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("read %d bytes, err %v; want %d bytes", len(got), err, len(want))
			}
			if read.info == nil || read.info.Size() != int64(size) || !read.info.Mode().IsRegular() {
				t.Fatalf("info = %v", read.info)
			}
		})
	}
	for _, name := range []string{"missing.ts", ".", "bad\\name"} {
		read := &diskRead{FS: os.DirFS(directory)}
		_, err := read.ReadFile(name)
		_, want := fs.ReadFile(os.DirFS(directory), name)
		if err == nil || want == nil || rule.FailureCode(err) != rule.FailureCode(want) || read.info != nil {
			t.Errorf("%s: failure %v (%s), want %v (%s), info %v", name, err, rule.FailureCode(err), want, rule.FailureCode(want), read.info)
		}
	}
}

func TestScanFSStatAnswersFromTheRead(t *testing.T) {
	directory := tspath.NormalizeSlashes(t.TempDir())
	path := directory + "/source.ts"
	unread := directory + "/other.ts"
	for _, file := range []string{path, unread} {
		if err := os.WriteFile(file, []byte("\xff\xfeA\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	shared := newDiskScanFS()
	shared.watch = &inputWatch{}
	job := newJobFS(shared, nil)
	if text, ok := job.ReadFile(path); !ok || text != "A" {
		t.Fatalf("text = %q, ok = %v", text, ok)
	}
	for _, file := range []string{path, unread} {
		if err := os.WriteFile(file, []byte("a longer replacement"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := job.Stat(path)
	if info == nil || info.Name() != want.Name() || info.Size() != want.Size() || info.Mode() != want.Mode() ||
		!info.ModTime().Equal(want.ModTime()) || info.IsDir() {
		t.Fatalf("stat of the read file = %v, want %v", info, want)
	}
	if raw, ok := job.ReadFileBytes(path); !ok || int64(len(raw)) != info.Size() {
		t.Fatalf("bytes = %x, size %d", raw, info.Size())
	}
	if info := job.Stat(unread); info == nil || info.Size() != int64(len("a longer replacement")) {
		t.Fatalf("stat of an unread file = %v", info)
	}
	if info := job.Stat(directory); info == nil || !info.IsDir() {
		t.Fatalf("stat of the directory = %v", info)
	}
	observed := shared.watch.snapshot()
	if !slices.Equal(observed.Files, []string{unread, path}) || !slices.Equal(observed.Probes, []string{directory}) {
		t.Fatalf("observed %+v", observed)
	}
	if inputs := job.inputs(); inputs == nil || len(inputs.Files) != 3 {
		t.Fatalf("inputs = %+v", inputs)
	}
}

func TestJobInputsAreDeterministicUnderConcurrency(t *testing.T) {
	files := map[string]string{}
	var operations []string
	for index := range 64 {
		directory := fmt.Sprintf("/repo/d%d", index%8)
		file := fmt.Sprintf("%s/f%d.ts", directory, index)
		files[file] = strings.Repeat("x", index)
		operations = append(operations, "read "+file, "probe "+directory+fmt.Sprintf("/missing%d.ts", index),
			"list "+directory, "real "+file)
	}
	disk := vfstest.FromMap(files, true)
	run := func(order []string, workers int) []byte {
		job := newJobFS(newScanFS(disk), nil)
		var wait sync.WaitGroup
		next := make(chan string)
		for range workers {
			wait.Go(func() {
				for operation := range next {
					kind, path, _ := strings.Cut(operation, " ")
					switch kind {
					case "read":
						job.ReadFile(path)
					case "probe":
						job.FileExists(path)
					case "list":
						job.GetAccessibleEntries(path)
					case "real":
						job.Realpath(path)
					}
				}
			})
		}
		for _, operation := range order {
			next <- operation
		}
		close(next)
		wait.Wait()
		inputs := job.inputs()
		if inputs == nil {
			t.Fatal("no inputs")
		}
		return []byte(fmt.Sprint(inputs.Files, inputs.Listings, inputs.Realpaths))
	}
	serial := run(operations, 1)
	random := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		shuffled := slices.Clone(operations)
		random.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if concurrent := run(shuffled, 16); !reflect.DeepEqual(concurrent, serial) {
			t.Fatalf("concurrent inputs differ:\n%s\nwant\n%s", concurrent, serial)
		}
	}
}
