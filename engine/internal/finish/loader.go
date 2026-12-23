package finish

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// fileLoader is the site-fix file cache over the session's sources: one *sitefix.File per file, whatever name a
// finding or fix target uses for it, and the session's parse when it is of the same text.
type fileLoader struct {
	env   *Env
	mutex sync.Mutex
	files map[string]func() *sitefix.File
}

// Loader returns a site-fix loader that serves the session's texts and trees. It is safe for concurrent use.
func (e *Env) Loader() sitefix.Loader {
	return &fileLoader{env: e, files: map[string]func() *sitefix.File{}}
}

func (l *fileLoader) Load(name string) *sitefix.File {
	absolute := l.env.Resolve(name)
	key := absolute
	if l.env.Path.IsWindows() {
		key = jskit.ToLowerCase(absolute)
	}
	l.mutex.Lock()
	load := l.files[key]
	if load == nil {
		load = sync.OnceValue(func() *sitefix.File { return l.read(name, absolute) })
		l.files[key] = load
	}
	l.mutex.Unlock()
	return load()
}

func (l *fileLoader) read(name, absolute string) *sitefix.File {
	text, ok := l.env.Sources.Read(absolute)
	if !ok {
		return nil
	}
	tree := l.env.Sources.Tree(absolute)
	if tree != nil && tree.Text() != text {
		tree = nil
	}
	return sitefix.NewFile(name, absolute, text, tree)
}
