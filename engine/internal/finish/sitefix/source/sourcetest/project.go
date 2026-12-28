package sourcetest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// Project is a folder of files whose fixes a test builds with one registry, as one run does.
type Project struct {
	Folder   string
	Registry sitefix.Registry
}

// NewProject writes files into a fresh temporary folder.
func NewProject(t *testing.T, registry sitefix.Registry, files map[string]string) *Project {
	t.Helper()
	built := &Project{Folder: t.TempDir(), Registry: registry}
	for name, text := range files {
		built.Write(t, name, text)
	}
	return built
}

// Write puts text at name inside the project folder.
func (p *Project) Write(t *testing.T, name string, text string) {
	t.Helper()
	target := filepath.Join(p.Folder, name)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Build runs the builder of a rule on the finding at the first occurrence of marker in the file.
func (p *Project) Build(t *testing.T, ruleID string, name string, marker string, members ...jsv.Member) *sitefix.Result {
	t.Helper()
	loader := NewDiskLoader(p.Folder)
	file := loader.Load(name)
	offset := strings.Index(file.Text, marker)
	if offset < 0 {
		t.Fatalf("%s does not hold %q", name, marker)
	}
	finding := jsv.NewObject(append([]jsv.Member{{Key: "file", Value: name}, {Key: "message", Value: ""}}, members...)...)
	return p.Registry[ruleID](sitefix.Input{
		Finding: finding, Node: sitefix.NodeAt(file, offset), File: file, Offset: offset, Load: loader,
	})
}
