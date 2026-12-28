package workspace

import "path/filepath"

// DiscoverWatched plans one refresh of `loadwise perf|rel|a11y --watch`: the programs of the one project config,
// without the inferred files, markup, workspace packages and standalone sweeps a one-shot scan adds.
func DiscoverWatched(cwd string, options Options, command string) (*Source, error) {
	p := newPlanner(cwd, options)
	source := &Source{Commands: []string{command}, Project: options.Project, Notes: []string{}}
	p.notes = &source.Notes
	err := run(func() {
		p.options.Project = source.Project
		config := p.resolveConfig(source.Project)
		source.Directory = filepath.Dir(config)
		source.Entries = p.projectConfigs(config)
		source.Programs = p.planPrograms(source.Entries, nil)
	})
	return source, err
}
