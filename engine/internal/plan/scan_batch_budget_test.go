package plan

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func preparedBatchRun(directory string, limit int) *sourceRun {
	skipped := &coveragenotes.SkippedFiles{}
	return &sourceRun{
		cwd:          directory,
		source:       &workspace.Source{},
		host:         factReader{source: "export const value = 1"},
		components:   sharedmisc.NewComponentScripts(osvfs.FS(), &skipped.Entries, filepath.ToSlash),
		timings:      &PlanTimings{},
		skipped:      skipped,
		notes:        &[]string{},
		stats:        newStatCache(nil),
		packages:     map[string][][2]string{fileKey(directory): nil},
		packageOf:    filepath.Dir,
		analyzesRoot: func(string, string) bool { return true },
		getenv: func(name string) string {
			if name == batchSourceBytesVariable {
				return strconv.Itoa(limit)
			}
			return ""
		},
	}
}

func TestPreparedConfigBatchBudget(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "tsconfig.json")
	first := filepath.Join(directory, "z.ts")
	second := filepath.Join(directory, "a.ts")
	types := filepath.Join(directory, "types.d.ts")
	roots := []string{first, types, second}
	for _, test := range []struct {
		name   string
		config string
		limit  int
		inputs [][]string
	}{
		{"below", config, 91, [][]string{{first, second}}},
		{"equal", config, 90, [][]string{{first, second}}},
		{"above", config, 89, [][]string{{second}, {first}}},
		{"standalone", "", 1, [][]string{{first, second}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := preparedBatchRun(directory, test.limit)
			for _, path := range []string{first, second} {
				run.stats.files[path] = fileStat{regular: true, size: 40}
			}
			run.stats.files[types] = fileStat{regular: true, size: 10}
			run.scan(roots, tsconfig.NewObject(), func(string) bool { return true }, test.config)
			if len(run.pending) != len(test.inputs) {
				t.Fatalf("got %d batches, want %d", len(run.pending), len(test.inputs))
			}
			for index, expected := range test.inputs {
				job := run.pending[index]
				if !slices.Equal(job.inputs, expected) || !slices.Contains(job.roots, types) ||
					len(job.roots) != len(expected)+1 || job.sourceBytes != 40*len(expected)+10 {
					t.Errorf("batch %d inputs=%v roots=%v size=%d", index, job.inputs, job.roots, job.sourceBytes)
				}
			}
		})
	}
}

func TestConfigBatchVirtualAndSharedRoots(t *testing.T) {
	directory := t.TempDir()
	component := filepath.Join(directory, "view.vue")
	if err := os.WriteFile(component, []byte(`<script lang="ts">export const value = 1</script>`), 0600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(directory, "shared.ts")
	run := preparedBatchRun(directory, 40)
	run.stats.files[shared] = fileStat{regular: true, size: 40}
	owner := filepath.Join(directory, "owner.json")
	run.analyzesRoot = func(config, file string) bool { return config == owner || file != shared }
	for _, config := range []string{filepath.Join(directory, "sibling.json"), owner} {
		run.scan([]string{shared, filepath.ToSlash(component)}, tsconfig.NewObject(), func(string) bool { return true }, config)
	}
	if len(run.pending) != 2 {
		t.Fatalf("got %d jobs, want two", len(run.pending))
	}
	first, second := run.pending[0], run.pending[1]
	if len(first.virtualScripts) != 1 || len(first.roots) != 2 || first.roots[0] != shared ||
		!slices.Equal(first.inputs, first.roots[1:]) || first.sourceBytes != 40+utf16Length(first.virtualScripts[0][1]) {
		t.Fatalf("sibling roots=%v inputs=%v scripts=%v size=%d", first.roots, first.inputs, first.virtualScripts, first.sourceBytes)
	}
	if !slices.Equal(second.inputs, []string{shared}) || !slices.Equal(second.roots, second.inputs) || second.sourceBytes != 40 {
		t.Fatalf("owner roots=%v inputs=%v size=%d", second.roots, second.inputs, second.sourceBytes)
	}
}

// Use a prepared stat cache, as after existingRootFiles. Include ownership filtering
// and scheduling, but exclude disk reads and compiler work.
func BenchmarkPreparedConfigBatch(b *testing.B) {
	const count = 10_000
	directory := b.TempDir()
	config := filepath.Join(directory, "tsconfig.json")
	run := preparedBatchRun(directory, defaultBatchSourceBytes)
	roots := make([]string, count)
	for index := range roots {
		roots[index] = filepath.Join(directory, "source"+strconv.Itoa(index)+".ts")
		run.stats.files[roots[index]] = fileStat{regular: true, size: 1024}
	}
	options := tsconfig.NewObject()
	b.ReportAllocs()
	for b.Loop() {
		run.pending = nil
		run.scan(roots, options, func(string) bool { return true }, config)
		if len(run.pending) != 1 || len(run.pending[0].inputs) != count || run.pending[0].sourceBytes != count*1024 {
			b.Fatal("prepared inputs changed")
		}
	}
}
