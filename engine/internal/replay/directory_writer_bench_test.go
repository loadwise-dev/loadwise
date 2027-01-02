//go:build windows || linux || darwin

package replay

import (
	"os"
	"path/filepath"
	"testing"
)

// Repeated records share the same listing within one verification pass. This
// keeps the benchmark focused on digest work, not opening thousands of folders.
func BenchmarkManifestVerificationWriter(b *testing.B) {
	folder := b.TempDir()
	for _, name := range []string{"app", "lib", "src", "test"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
			b.Fatal(err)
		}
	}
	for _, sample := range []struct {
		name   string
		record directory
	}{
		{"swept", directory{path: folder, depth: depthSwept}},
		{"named", directory{path: folder, depth: depthNames, names: []string{"app"}}},
	} {
		b.Run(sample.name, func(b *testing.B) {
			digest, err := newDisk().digestOf(&sample.record, nil)
			if err != nil {
				b.Fatal(err)
			}
			const recordsPerPass = 1024
			sample.record.digest = digest
			entry := manifest{directories: make([]directory, recordsPerPass)}
			for i := range entry.directories {
				entry.directories[i] = sample.record
			}
			b.ReportAllocs()
			for b.Loop() {
				if changed := entry.changed(); changed != "" {
					b.Fatal(changed)
				}
			}
		})
	}
}
