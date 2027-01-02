package watch

// watch-config.ts: config files and rule packs may sit outside the watched tree or behind symlinks.

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

var projectConfigNames = []string{"tsconfig.json", "jsconfig.json"}

type watchConfig struct {
	options   Options
	directory string
	explicit  *string
	files     []string
	// previous is the last config that loaded.
	previous  *lwconfig.Loaded
	lastValid []string
}

func newWatchConfig(directory string, explicit *string, options Options) *watchConfig {
	config := &watchConfig{options: options, directory: directory, explicit: explicit}
	if explicit == nil {
		config.files = []string{filepath.Join(directory, lwconfig.ConfigFileName),
			filepath.Join(directory, lwconfig.JSONCConfigFileName)}
	} else {
		config.files = []string{resolvePath(options.Cwd, *explicit)}
	}
	return config
}

// dependencies are the files the config loads beside itself. A broken config keeps the last valid chain, and names
// the broken files so their repair triggers a scan.
func (config *watchConfig) dependencies() ([]string, error) {
	attempted, loaded, err := lwconfig.ConfigDependencies(config.directory, config.explicit, config.options.Cwd,
		config.options.Getenv)
	if err != nil {
		return append(slices.Clone(config.lastValid), attempted...), nil
	}
	config.previous, config.lastValid = loaded, attempted
	return slices.Clone(attempted), nil
}

// Match whole keys, including unquoted ones. Escapes and UTF-16 still require the compiler.
var configWithDependencies = regexp.MustCompile(`\b(extends|references)\b|\\|\x00`)

func projectIdentity(config string) string {
	if resolved, err := observed.Realpath(config); err == nil {
		return inputKey(resolved)
	}
	return inputKey(config)
}

// readTsconfig turns a failure inside the compiler into an error, which the watch prints before it waits again.
func readTsconfig(config string) (files, extended []string, err error) {
	defer func() {
		if panicked := recover(); panicked != nil {
			err = fmt.Errorf("%v", panicked)
		}
	}()
	files, extended, references := syntaxops.ReadTsconfig(config)
	if len(references) == 0 {
		return files, extended, nil
	}
	seen := map[string]bool{inputKey(config): true}
	expanded := map[string]bool{projectIdentity(config): true}
	for index := 0; index < len(references); index++ {
		project := references[index]
		key := inputKey(project)
		if seen[key] {
			continue
		}
		seen[key] = true
		// Poll each spelling for restoration or retargeting, but don't follow a linked directory back into itself.
		extended = append(extended, project)
		identity := projectIdentity(project)
		if expanded[identity] {
			continue
		}
		expanded[identity] = true
		contents, readErr := observed.ReadFile(project)
		if readErr != nil || !configWithDependencies.Match(contents) {
			continue
		}
		_, bases, children := syntaxops.ReadTsconfig(project)
		extended = append(extended, bases...)
		references = append(references, children...)
	}
	return files, extended, nil
}

func compilerDependencies(config string) ([]string, error) {
	// A compiler query lists the whole project. Avoid it when there are no other configs. A missing or unreadable
	// config is the compiler's to report.
	if contents, err := observed.ReadFile(config); err == nil && !configWithDependencies.Match(contents) {
		return nil, nil
	}
	_, extended, err := readTsconfig(config)
	return extended, err
}

func isRegularFile(path string) bool {
	info, err := observed.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func projectConfig(directory string) string {
	for _, name := range projectConfigNames {
		if candidate := filepath.Join(directory, name); isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

var (
	implementationSource = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	declarationSource    = jsre.MustCompile(`\.d\.[cm]?ts$`, "i")
)

func includesSourceUnder(files []string, directory string) bool {
	return slices.ContainsFunc(files, func(file string) bool {
		return implementationSource.Test(file) && !declarationSource.Test(file) &&
			system.IsPathInsideOrEqual(directory, filepath.FromSlash(file))
	})
}

// coveringDependencies walks as coveringConfig does and returns every config it looked for or read, with the covering
// one ("" without it).
func coveringDependencies(directory string) (covering string, dependencies []string, err error) {
	current := filepath.Clean(directory)
	for !isPackageRoot(current) {
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
		for _, name := range projectConfigNames {
			candidate := filepath.Join(current, name)
			// Creating or editing a nearer config can change which project covers the source folder.
			dependencies = append(dependencies, candidate)
			if !isRegularFile(candidate) {
				continue
			}
			files, extended, err := readTsconfig(candidate)
			if err != nil {
				return "", dependencies, err
			}
			dependencies = append(dependencies, extended...)
			if includesSourceUnder(files, directory) {
				return candidate, dependencies, nil
			}
		}
	}
	return "", dependencies, nil
}

func isPackageRoot(directory string) bool {
	if isRegularFile(filepath.Join(directory, "package.json")) {
		return true
	}
	_, err := observed.Stat(filepath.Join(directory, ".git"))
	return err == nil
}

// dependenciesForCheck adds what a check reads of the compiler config that covers the folder.
func (config *watchConfig) dependenciesForCheck() ([]string, error) {
	inherited, err := config.dependencies()
	if err != nil {
		return nil, err
	}
	if local := projectConfig(config.directory); local != "" {
		dependencies, err := compilerDependencies(local)
		return append(inherited, dependencies...), err
	}
	compiler, looked, err := coveringDependencies(config.directory)
	if err != nil {
		return nil, err
	}
	tracked := append(inherited, looked...)
	// A source child reads the covering package's policy unless --config overrides it.
	if compiler != "" && config.explicit == nil {
		owner := newWatchConfig(filepath.Dir(compiler), nil, config.options)
		owned, err := owner.dependencies()
		if err != nil {
			return nil, err
		}
		tracked = append(append(tracked, owner.files...), owned...)
	}
	return tracked, nil
}

var nextConfigNames = []string{"next.config.js", "next.config.mjs", "next.config.ts", "next.config.mts"}

func nextConfigFiles(directory string) []string {
	files := make([]string, len(nextConfigNames))
	for index, name := range nextConfigNames {
		files[index] = filepath.Join(directory, name)
	}
	return files
}

// nextEnvDependencies are next-env-dependencies.ts: the next.config files of the package that owns the folder, and
// every manifest looked for on the way.
func nextEnvDependencies(directory string) []string {
	var dependencies []string
	for current := filepath.Clean(directory); ; current = filepath.Dir(current) {
		manifest := filepath.Join(current, "package.json")
		dependencies = append(dependencies, manifest)
		if info, err := observed.Lstat(manifest); err == nil {
			if info.Mode().IsRegular() {
				dependencies = append(dependencies, nextConfigFiles(current)...)
			}
			return dependencies
		}
		if _, err := observed.Lstat(filepath.Join(current, ".git")); err == nil || filepath.Dir(current) == current {
			return dependencies
		}
	}
}
