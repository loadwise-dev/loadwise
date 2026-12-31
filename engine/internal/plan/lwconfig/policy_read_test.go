package lwconfig

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const checkedPack = `{"version":1,"namespace":"team","rules":[{"id":"no-legacy","kind":"forbid-static-import","module":"legacy","message":"Use the supported package."}]}`

// Each reader of a checked policy file, with the messages it gives for one that changed or outgrew its limit.
var checkedReaders = []struct {
	name, changed, tooLarge string
	limit                   int
	read                    func(folder, filename string) error
}{
	{"rule pack", "Rule pack changed while opening: team.loadwise-rules.json", "at most 1 MiB", maxPackBytes,
		func(folder, filename string) error {
			_, err := loadRulePacks(folder, []string{filepath.Base(filename)}, nil)
			return err
		}},
	{"inherited config", "Inherited config changed before it could be read: ", "exceeds the limit of 256 KiB", maxEditorPolicyBytes,
		func(_, filename string) error {
			_, err := readInheritedEditorConfig(filename)
			return err
		}},
}

func TestPolicyFilesAreReadThroughTheCheckedHandle(t *testing.T) {
	original := openPolicy
	t.Cleanup(func() { openPolicy = original })
	for _, reader := range checkedReaders {
		for _, test := range []struct {
			name    string
			change  func(t *testing.T, filename string)
			problem string
			opens   int
		}{
			{"unchanged", func(*testing.T, string) {}, "", 1},
			{"swapped for another file", func(t *testing.T, filename string) {
				if err := os.Rename(filename+".other", filename); err != nil {
					t.Fatal(err)
				}
			}, reader.changed, 1},
			{"grown after inspection", func(t *testing.T, filename string) {
				if err := os.Truncate(filename, int64(reader.limit)+1); err != nil {
					t.Fatal(err)
				}
			}, reader.tooLarge, 1},
		} {
			t.Run(reader.name+" "+test.name, func(t *testing.T) {
				folder, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				filename := filepath.Join(folder, "team.loadwise-rules.json")
				for _, name := range []string{filename, filename + ".other"} {
					if err := os.WriteFile(name, []byte(checkedPack), 0o666); err != nil {
						t.Fatal(err)
					}
				}
				var opened []*os.File
				openPolicy = func(name string) (*os.File, error) {
					test.change(t, filename)
					file, err := original(name)
					opened = append(opened, file)
					return file, err
				}
				err = reader.read(folder, filename)
				if test.problem == "" && err != nil || test.problem != "" && (err == nil || !strings.Contains(err.Error(), test.problem)) {
					t.Errorf("%v, want %q", err, test.problem)
				}
				if len(opened) != test.opens {
					t.Fatalf("%d opens", len(opened))
				}
				if _, err := opened[0].Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
					t.Errorf("the file is left open: %v", err)
				}
			})
		}
		t.Run(reader.name+" already too large", func(t *testing.T) {
			folder, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			filename := filepath.Join(folder, "team.loadwise-rules.json")
			if err := os.WriteFile(filename, []byte(strings.Repeat(" ", reader.limit+1)), 0o666); err != nil {
				t.Fatal(err)
			}
			openPolicy = func(name string) (*os.File, error) {
				t.Errorf("opened %s", name)
				return original(name)
			}
			if err := reader.read(folder, filename); err == nil || !strings.Contains(err.Error(), reader.tooLarge) {
				t.Errorf("%v", err)
			}
		})
	}
}
