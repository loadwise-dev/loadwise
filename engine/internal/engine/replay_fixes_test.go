package engine_test

// Fixes of the recorded cases, attached through finish/sitefix as a real check attaches them.

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// devicePrefix is how a recording spells the root of its memory file system (`\\.\nul` in `\\.\nul\vfs\1`).
var devicePrefix = regexp.MustCompile(`^//[^/]+/[^/]+/`)

// fixDisk is the folder fix cases are written to: some builders read the project from disk, as a real check does.
var fixDisk string

func posixName(name string) string {
	return devicePrefix.ReplaceAllString(tspath.NormalizeSlashes(name), "/")
}

// diskProject is one case's files on disk with the access the builders need. A recorded path /vfs/1/a.ts lives at
// <folder>/vfs/1/a.ts.
type diskProject struct {
	folder, root string
	files        map[string]string
	fs           vfs.FS
}

// newDiskProject writes the files, named by recorded paths, below a new folder; root is a recorded path.
func newDiskProject(root string, files map[string]string) (*diskProject, error) {
	folder, err := os.MkdirTemp(fixDisk, "case")
	if err != nil {
		return nil, err
	}
	folder = tspath.NormalizeSlashes(folder)
	project := &diskProject{folder: folder, root: path.Join(folder, driveless(root)), files: map[string]string{}}
	if err := os.MkdirAll(project.root, 0o755); err != nil {
		return nil, err
	}
	for name, text := range files {
		at := project.absolute(name)
		project.files[at] = text
		if err := os.MkdirAll(path.Dir(at), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			return nil, err
		}
	}
	project.fs, err = engine.NewReplayFS(project.root, project.files)
	return project, err
}

// driveless is a recorded path without its device or drive, so that it can sit below a folder.
func driveless(name string) string {
	name = posixName(name)
	if len(name) > 1 && name[1] == ':' {
		return name[2:]
	}
	return name
}

func (p *diskProject) absolute(name string) string {
	name = tspath.NormalizeSlashes(name)
	if strings.HasPrefix(name, p.folder+"/") || name == p.folder {
		return path.Clean(name)
	}
	if name = driveless(name); path.IsAbs(name) {
		return path.Join(p.folder, name)
	}
	return path.Join(p.root, name)
}

// recorded spells the folder's paths inside JSON text as the recording did, on the device or drive it used.
func (p *diskProject) recorded(text string, device string) string {
	backslashes := strings.ReplaceAll(p.folder, "/", `\\`)
	return strings.NewReplacer(p.folder+"/", device, backslashes+`\\`, strings.ReplaceAll(device, "/", `\\`)).Replace(text)
}

func (p *diskProject) Root() string { return p.root }

func (p *diskProject) ReadFile(file string) (string, bool) {
	text, ok := p.files[p.absolute(file)]
	return text, ok
}

func (p *diskProject) ReadDir(directory string) ([]string, bool) {
	name := p.absolute(directory)
	if !p.fs.DirectoryExists(name) {
		return nil, false
	}
	entries := p.fs.GetAccessibleEntries(name)
	names := append(entries.Files, entries.Directories...)
	slices.Sort(names)
	return names, true
}

func (p *diskProject) CompilerOptions(absolute string) *core.CompilerOptions {
	name := p.absolute(absolute)
	return maintinputs.CreateResolver(p.fs, p.root, []string{name}, nil, nil).OptionsFor(name)
}

func (p *diskProject) ListFiles() ([]string, bool) {
	var names []string
	for name := range p.files {
		if below, ok := strings.CutPrefix(name, p.root+"/"); ok && !strings.Contains("/"+below, "/node_modules/") {
			names = append(names, below)
		}
	}
	slices.Sort(names)
	return names, true
}

// projectSources serves the project's texts to the source builders.
type projectSources struct{ project *diskProject }

func (s projectSources) Read(absolute string) (string, bool) {
	text, ok := s.project.files[s.project.absolute(absolute)]
	return strings.TrimPrefix(text, "\uFEFF"), ok
}

func (s projectSources) Tree(string) *ast.SourceFile { return nil }

// projectLoader serves a fix builder the project's files, one *sitefix.File per file as a loader must: builders compare
// syntax nodes of two loads. The maintainability builders stay below the root.
type projectLoader struct {
	project   *diskProject
	belowRoot bool
	mutex     sync.Mutex
	files     map[string]*sitefix.File
}

func newProjectLoader(project *diskProject, belowRoot bool) *projectLoader {
	return &projectLoader{project: project, belowRoot: belowRoot, files: map[string]*sitefix.File{}}
}

func (l *projectLoader) Load(name string) *sitefix.File {
	absolute := l.project.absolute(name)
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if file, ok := l.files[absolute]; ok {
		return file
	}
	var file *sitefix.File
	if text, ok := l.project.files[absolute]; ok && (!l.belowRoot || strings.HasPrefix(absolute, l.project.root+"/")) {
		file = sitefix.NewFile(name, absolute, text, nil)
	}
	l.files[absolute] = file
	return file
}

// tagged is the recording's spelling of a JavaScript Set or Map.
type tagged struct {
	Items []string `json:"$set"`
	Pairs [][2]any `json:"$map"`
}

type recordedFixOptions struct {
	Comments            *bool                  `json:"comments"`
	Boundaries          []model.FolderBoundary `json:"boundaries"`
	ProjectFiles        []string               `json:"projectFiles"`
	ImportSelection     json.RawMessage        `json:"importSelection"`
	StrictnessPreview   bool                   `json:"strictnessPreview"`
	IdentifierIndex     *tagged                `json:"identifierIndex"`
	IdentifierWitnesses *tagged                `json:"identifierWitnesses"`
}

func (recorded *recordedFixOptions) maint(project *diskProject) maint.Options {
	paths := winrecording.HostFlavor()
	options := maint.Options{
		NoComments:        recorded.Comments != nil && !*recorded.Comments,
		Boundaries:        recorded.Boundaries,
		ProjectFiles:      recorded.ProjectFiles,
		StrictnessPreview: recorded.StrictnessPreview,
		Project:           project,
		Paths:             &paths,
		FS:                project.fs,
	}
	var all string
	var selection tagged
	if json.Unmarshal(recorded.ImportSelection, &all) == nil {
		options.ImportSelectionAll = all == "all"
	} else if json.Unmarshal(recorded.ImportSelection, &selection) == nil && selection.Items != nil {
		options.ImportSelection = map[string]bool{}
		for _, id := range selection.Items {
			options.ImportSelection[id] = true
		}
	}
	if recorded.IdentifierIndex != nil {
		options.IdentifierIndex = map[string]string{}
		for _, pair := range recorded.IdentifierIndex.Pairs {
			options.IdentifierIndex[fmt.Sprint(pair[0])] = fmt.Sprint(pair[1])
		}
	}
	if recorded.IdentifierWitnesses != nil {
		options.IdentifierWitnesses = map[string][]string{}
		for _, pair := range recorded.IdentifierWitnesses.Pairs {
			files, _ := pair[1].([]any)
			for _, file := range files {
				name := fmt.Sprint(pair[0])
				options.IdentifierWitnesses[name] = append(options.IdentifierWitnesses[name], fmt.Sprint(file))
			}
		}
	}
	return options
}

type fixCase struct {
	Golden struct {
		Root   string            `json:"root"`
		Cwd    string            `json:"cwd"`
		Files  map[string]string `json:"files"`
		Policy struct {
			Findings []json.RawMessage `json:"findings"`
			Tool     string            `json:"tool"`
		} `json:"policy"`
		Config struct {
			FixOptions recordedFixOptions `json:"fixOptions"`
		} `json:"config"`
	} `json:"golden"`
}

// attachRecordedFixes replays an attachSiteFixes call on the findings the test passed to it.
func attachRecordedFixes(recorded *recordedCase) ([]json.RawMessage, error) {
	var parsed fixCase
	if err := json.Unmarshal(recorded.line, &parsed); err != nil {
		return nil, err
	}
	golden := &parsed.Golden
	findings, err := parseFindings(golden.Policy.Findings)
	if err != nil {
		return nil, err
	}
	root := golden.Root
	if root == "" {
		root = golden.Cwd
	}
	files := map[string]string{}
	for name, text := range golden.Files {
		if recordedName := driveless(name); !path.IsAbs(recordedName) {
			name = path.Join(driveless(root), recordedName)
		}
		files[name] = text
	}
	project, err := newDiskProject(root, files)
	if err != nil {
		return nil, err
	}
	options := &golden.Config.FixOptions
	if golden.Policy.Tool == "maint" {
		maint.Attach(findings, newProjectLoader(project, true), options.maint(project))
	} else {
		attachSource(project, findings, options)
	}
	device := devicePrefix.FindString(tspath.NormalizeSlashes(golden.Root))
	if device == "" {
		device = "/"
	}
	return encodeFindings(findings, func(text string) string { return project.recorded(text, device) }), nil
}

// attachReplayedFixes attaches the fixes of a replayed scan's findings.
func attachReplayedFixes(recorded *recordedCase, replayed []json.RawMessage) ([]json.RawMessage, error) {
	layout, err := engine.ReplayedProjectOf(recorded.line)
	if err != nil {
		return nil, err
	}
	var parsed fixCase
	if err := json.Unmarshal(recorded.line, &parsed); err != nil {
		return nil, err
	}
	if recorded.Golden.Checker == "maint" {
		return attachReplayedMaintFixes(&parsed, replayed)
	}
	findings, err := parseFindings(replayed)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for name, text := range layout.Files {
		files[posixName(name)] = text
	}
	// A finding names its file as the report does; the replay's files sit where the layout put them.
	for name := range findingFiles(findings) {
		if text, ok := layout.Files[layout.Absolute(name)]; ok {
			files[name] = text
		}
	}
	project, err := newDiskProject(layout.Cwd, files)
	if err != nil {
		return nil, err
	}
	attachSource(project, findings, &parsed.Golden.Config.FixOptions)
	for _, finding := range findings {
		restoreChangedFiles(finding, func(file string) string {
			below, ok := strings.CutPrefix(strings.ReplaceAll(file, `\`, "/"), project.folder)
			if !ok {
				return file
			}
			restored := layout.Restore(below)
			if strings.Contains(file, `\`) {
				return strings.ReplaceAll(restored, "/", `\`)
			}
			return restored
		})
	}
	return encodeFindings(findings, func(text string) string { return project.recorded(text, "/") }), nil
}

// attachReplayedMaintFixes attaches the fixes of a replayed maintainability scan, whose files are project-relative.
func attachReplayedMaintFixes(parsed *fixCase, replayed []json.RawMessage) ([]json.RawMessage, error) {
	findings, err := parseFindings(replayed)
	if err != nil {
		return nil, err
	}
	const root = "/project"
	files := map[string]string{}
	for name, text := range parsed.Golden.Files {
		files[path.Join(root, name)] = text
	}
	project, err := newDiskProject(root, files)
	if err != nil {
		return nil, err
	}
	maint.Attach(findings, newProjectLoader(project, true), parsed.Golden.Config.FixOptions.maint(project))
	return encodeFindings(findings, func(text string) string { return text }), nil
}

// restoreChangedFiles respells the files of a fix's changes.
func restoreChangedFiles(finding *jsv.Object, restore func(string) string) {
	fix, ok := finding.Get("fix").(*jsv.Object)
	if !ok {
		return
	}
	changes, _ := fix.Get("changes").([]any)
	for _, item := range changes {
		if change, isObject := item.(*jsv.Object); isObject {
			change.Set("file", restore(change.Str("file")))
		}
	}
}

func findingFiles(findings []*jsv.Object) map[string]bool {
	names := map[string]bool{}
	for _, finding := range findings {
		if name := finding.Str("file"); name != "" {
			names[name] = true
		}
	}
	return names
}

func attachSource(project *diskProject, findings []*jsv.Object, options *recordedFixOptions) {
	environment := &finish.Env{
		Cwd: project.root, Path: winrecording.HostFlavor(), Sources: projectSources{project}, FS: project.fs,
		TempDir: recordedTemp, TempRoot: recordedTemp,
	}
	registry := source.BuildersWith(environment.SourceBuilderOptions())
	sitefix.AttachSource(findings, newProjectLoader(project, false), registry, sitefix.Options{NoComments: options.Comments != nil && !*options.Comments})
}

func parseFindings(raw []json.RawMessage) ([]*jsv.Object, error) {
	findings := make([]*jsv.Object, len(raw))
	for index, text := range raw {
		value, err := jsv.Parse(string(text))
		if err != nil {
			return nil, err
		}
		object, ok := value.(*jsv.Object)
		if !ok {
			return nil, fmt.Errorf("finding %d is not an object", index+1)
		}
		findings[index] = object
	}
	return findings, nil
}

func encodeFindings(findings []*jsv.Object, restore func(string) string) []json.RawMessage {
	encoded := make([]json.RawMessage, len(findings))
	for index, finding := range findings {
		encoded[index] = json.RawMessage(restore(jsv.MustStringify(finding, 0)))
	}
	return encoded
}
