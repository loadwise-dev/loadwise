package checkrun

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// maintFixes is prepareScanFixes of the maintainability CLI for an ordinary scan: attachSiteFixes with the scan's
// preview inputs and boundaries, no import selection and no strictness preview. It returns the rules of findings
// whose fix only the JavaScript builder can decide.
func (c *Context) maintFixes(scan *plan.MaintScan, options *fixOptions) func(findings []*jsv.Object) []string {
	return func(findings []*jsv.Object) []string {
		var mutex sync.Mutex
		var undecided []string
		seen := map[string]bool{}
		root := c.Env.Resolve(scan.Root)
		var sessionFS vfs.FS
		if c.Session != nil {
			sessionFS = c.Session.FS()
		}
		maintFS := c.Env.FS
		if sessionFS != nil {
			maintFS = sessionFS
		}
		maint.Attach(findings, newMaintLoader(c.Env.Path, root, sessionFS, c.Session), maint.Options{
			IdentifierIndex:     scan.IdentifierIndex,
			IdentifierWitnesses: scan.IdentifierWitnesses,
			ProjectFiles:        scan.ProjectFiles,
			Project:             maintProject{root: root, scan: scan, options: options, session: c.Session, fs: sessionFS},
			Paths:               &c.Env.Path,
			FS:                  maintFS,
			Boundaries:          scan.Boundaries,
			Undecided: func(finding *jsv.Object) {
				mutex.Lock()
				defer mutex.Unlock()
				if ruleID := finding.Str("ruleId"); !seen[ruleID] {
					seen[ruleID] = true
					undecided = append(undecided, ruleID)
				}
			},
			Stop: func() bool {
				mutex.Lock()
				defer mutex.Unlock()
				return len(undecided) > 0
			},
		})
		return undecided
	}
}

// maintLoader is createFileCache of maintainability/cli/site-fix.ts: project-relative files read once, refused
// outside the root or when not valid UTF-8, with a byte order mark dropped. Different files load concurrently.
type maintLoader struct {
	paths   nodepath.Flavor
	root    string
	fs      vfs.FS
	session *engine.Session
	files   sync.Map // name -> *maintEntry
}

type maintEntry struct {
	once sync.Once
	file *sitefix.File
}

func newMaintLoader(paths nodepath.Flavor, root string, fs vfs.FS, session *engine.Session) *maintLoader {
	return &maintLoader{paths: paths, root: root, fs: fs, session: session}
}

func (l *maintLoader) Load(name string) *sitefix.File {
	value, _ := l.files.LoadOrStore(name, &maintEntry{})
	entry := value.(*maintEntry)
	entry.once.Do(func() { entry.file = l.read(name) })
	return entry.file
}

func (l *maintLoader) read(name string) *sitefix.File {
	if strings.Contains(name, "\x00") {
		return nil
	}
	absolute := l.paths.Resolve(l.root, l.root, name)
	relative := l.paths.Relative(l.root, l.root, absolute)
	separator := `/`
	if l.paths == nodepath.Win32 {
		separator = `\`
	}
	if relative == "" || relative == ".." || strings.HasPrefix(relative, ".."+separator) || l.paths.IsAbsolute(relative) {
		return nil
	}
	var raw []byte
	if reader, ok := l.fs.(interface{ ReadFileBytes(string) ([]byte, bool) }); ok {
		var okRead bool
		raw, okRead = reader.ReadFileBytes(absolute)
		if !okRead {
			return nil
		}
	} else {
		var err error
		raw, err = os.ReadFile(absolute)
		if err != nil {
			return nil
		}
	}
	if !utf8.Valid(raw) {
		return nil
	}
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	if l.session != nil && !strings.HasPrefix(string(raw), "\uFEFF") {
		if parsed := l.session.ParseFile(absolute, text); parsed != nil {
			return sitefix.NewFile(name, absolute, text, parsed)
		}
	}
	return sitefix.NewFile(name, absolute, text, nil)
}

// maintProject is the project access of the maintainability builders, reading through the engine session cache.
type maintProject struct {
	root    string
	scan    *plan.MaintScan
	options *fixOptions
	session *engine.Session
	fs      vfs.FS
}

// fixOptions are the compiler options projectOptions read for each file, with the notes it printed: the JavaScript
// reads them once per source file with a new resolver, which notes a missing tsconfig base again each time.
type fixOptions struct {
	mutex  sync.Mutex
	byFile map[string]*fileOptions
}

type fileOptions struct {
	once    sync.Once
	options *core.CompilerOptions
	notes   []string
}

// noteCarrier is the disk with a program that collects the notes the resolver prints.
type noteCarrier struct {
	vfs.FS
	program *rule.Program
}

func (carrier noteCarrier) LoadwiseProgram() *rule.Program { return carrier.program }

func (p maintProject) Root() string { return p.root }

func (p maintProject) ReadFile(file string) (string, bool) {
	return sessionSources{session: p.session}.Read(filepath.Join(p.root, file))
}

// ReadDir is fs.readdirSync: the entry names in the order the file system lists them.
func (p maintProject) ReadDir(dir string) ([]string, bool) {
	directory, err := os.Open(filepath.Join(p.root, dir))
	if err != nil {
		return nil, false
	}
	defer directory.Close()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return nil, false
	}
	return names, true
}

func (p maintProject) CompilerOptions(absolute string) *core.CompilerOptions {
	name := tspath.NormalizePath(absolute)
	p.options.mutex.Lock()
	entry := p.options.byFile[name]
	if entry == nil {
		entry = &fileOptions{}
		p.options.byFile[name] = entry
	}
	p.options.mutex.Unlock()
	entry.once.Do(func() {
		baseFS := p.fs
		if baseFS == nil {
			baseFS = osvfs.FS()
		}
		program := &rule.Program{}
		resolver := maintinputs.CreateResolver(noteCarrier{FS: baseFS, program: program}, tspath.NormalizePath(p.root),
			[]string{name}, nil)
		entry.options = resolver.OptionsFor(name)
		entry.notes = program.TakeNotes()
	})
	return entry.options
}

// notes are the notes projectOptions printed; false when they differ, since the concurrent builders do not keep the
// order the JavaScript printed them in.
func (options *fixOptions) notes() ([]string, bool) {
	var lines []string
	distinct := map[string]bool{}
	for _, entry := range options.byFile {
		for _, note := range entry.notes {
			lines = append(lines, note)
			distinct[note] = true
		}
	}
	return lines, len(distinct) <= 1
}

func (p maintProject) ListFiles() ([]string, bool) { return p.scan.ListProject() }
