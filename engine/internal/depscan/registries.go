package depscan

// Reads the registry settings that decide which packages of a lockfile are private (depslock.Registries).

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depslock"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

type settingsFile struct{ kind, path string }

// pnpmModules is the kind of the file in which pnpm notes the registries of an install, as YAML or indented JSON.
const pnpmModules = "pnpm modules"

var lineEndComma = regexp.MustCompile(`(?m),[ \t]*\r?$`)

func (file settingsFile) registryFile(text string) depslock.RegistryFile {
	if file.kind == pnpmModules {
		// Without the commas, indented JSON reads as nested YAML maps.
		return depslock.RegistryFile{Kind: "pnpm", Text: lineEndComma.ReplaceAllString(text, "")}
	}
	return depslock.RegistryFile{Kind: file.kind, Text: text}
}

// npmVariable is an npm setting from the environment, in upper case as people write it or in lower case as npm exports
// it to the commands it runs.
func npmVariable(getenv func(string) string, name string) string {
	if value := getenv("NPM_CONFIG_" + strings.ToUpper(name)); value != "" {
		return value
	}
	return getenv("npm_config_" + name)
}

func resolvedFrom(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

// settingsFiles are the settings of the folders from scanned up to the lockfile's, then those of the user.
func settingsFiles(root, scanned string, getenv func(string) string) (project, user []settingsFile) {
	var folders []string
	for folder := scanned; ; folder = filepath.Dir(folder) {
		if relative, err := filepath.Rel(root, folder); err != nil || relative == "." || strings.HasPrefix(relative, "..") {
			break
		}
		folders = append(folders, folder)
	}
	for _, folder := range append(folders, root) {
		for _, file := range []settingsFile{{"yarn", ".yarnrc.yml"}, {"pnpm", "pnpm-workspace.yaml"}, {"rc", ".yarnrc"},
			{"rc", ".npmrc"}, {"bun", "bunfig.toml"}} {
			project = append(project, settingsFile{file.kind, filepath.Join(folder, file.path)})
		}
	}
	home, _ := os.UserHomeDir()
	user = []settingsFile{{"yarn", filepath.Join(home, ".yarnrc.yml")}, {"rc", filepath.Join(home, ".yarnrc")}}
	if configured := npmVariable(getenv, "userconfig"); configured != "" {
		user = append(user, settingsFile{"rc", resolvedFrom(root, configured)})
	}
	configHome := home
	if configured := getenv("XDG_CONFIG_HOME"); configured != "" && filepath.IsAbs(configured) {
		configHome = configured
		user = append(user, settingsFile{"rc", filepath.Join(configHome, ".npmrc")})
	}
	return project, append(user, settingsFile{"rc", filepath.Join(home, ".npmrc")}, settingsFile{"bun", filepath.Join(configHome, ".bunfig.toml")})
}

// pnpmGlobalFiles are pnpm's settings for every project of this user, and the registries it noted in the lockfile's
// own node_modules.
func pnpmGlobalFiles(root string, getenv func(string) string) []settingsFile {
	home, _ := os.UserHomeDir()
	folder := filepath.Join(home, ".config", "pnpm")
	switch configHome, localData := getenv("XDG_CONFIG_HOME"), getenv("LOCALAPPDATA"); {
	case configHome != "":
		folder = filepath.Join(configHome, "pnpm")
	case runtime.GOOS == "darwin":
		folder = filepath.Join(home, "Library", "Preferences", "pnpm")
	case runtime.GOOS == "windows" && localData != "":
		folder = filepath.Join(localData, "pnpm", "config")
	}
	return []settingsFile{{"rc", filepath.Join(folder, "rc")}, {"rc", filepath.Join(folder, "auth.ini")},
		{"pnpm", filepath.Join(folder, "config.yaml")}, pnpmModulesFile(root)}
}

func pnpmModulesFile(root string) settingsFile {
	return settingsFile{pnpmModules, filepath.Join(root, "node_modules", ".modules.yaml")}
}

// npmGlobalFiles are npm's settings for the whole machine: the file its environment names, or etc/npmrc below its
// prefix.
func npmGlobalFiles(root string, user []settingsFile, getenv func(string) string) []settingsFile {
	if configured := npmVariable(getenv, "globalconfig"); configured != "" {
		return []settingsFile{{"rc", resolvedFrom(root, configured)}}
	}
	var files []settingsFile
	for _, prefix := range npmPrefixes(root, user, getenv) {
		files = append(files, settingsFile{"rc", filepath.Join(prefix, "etc", "npmrc")})
	}
	return files
}

// npmPrefixes are the folders npm installs global packages in: the configured one, or those of a standard install.
func npmPrefixes(root string, user []settingsFile, getenv func(string) string) []string {
	if configured := npmVariable(getenv, "prefix"); configured != "" {
		return []string{resolvedFrom(root, configured)}
	}
	if configured := userPrefix(user, getenv); configured != "" {
		return []string{configured}
	}
	if configured := getenv("PREFIX"); configured != "" {
		return []string{resolvedFrom(root, configured)}
	}
	var prefixes []string
	if folder := getenv("APPDATA"); runtime.GOOS == "windows" && folder != "" {
		// The Node installer for Windows moves the prefix here.
		prefixes = append(prefixes, filepath.Join(folder, "npm"))
	}
	if node := getenv("LOADWISE_NODE_PATH"); node != "" {
		folder := filepath.Dir(node)
		if runtime.GOOS != "windows" {
			folder = filepath.Dir(folder)
		}
		prefixes = append(prefixes, folder)
	}
	return prefixes
}

var prefixSetting = regexp.MustCompile(`(?m)^[ \t]*prefix[ \t]*=[ \t]*["']?([^"'\r\n;#]+)`)

// userPrefix is the prefix a user's npmrc sets; "" when none sets an absolute one.
func userPrefix(user []settingsFile, getenv func(string) string) string {
	home, _ := os.UserHomeDir()
	for _, file := range user {
		if file.kind != "rc" || filepath.Base(file.path) == ".yarnrc" {
			continue
		}
		content, err := observed.ReadFile(file.path)
		if err != nil {
			continue
		}
		match := prefixSetting.FindStringSubmatch(system.DecodeUTF8(content))
		if match == nil {
			continue
		}
		prefix := os.Expand(strings.TrimSpace(match[1]), getenv)
		if below, found := strings.CutPrefix(prefix, "~/"); found {
			prefix = filepath.Join(home, below)
		}
		if filepath.IsAbs(prefix) {
			return prefix
		}
	}
	return ""
}

// defaultRegistrySources are where the package manager of a lockfile takes its plain registry from, strongest first:
// variables, then the settings files it reads.
func defaultRegistrySources(format, lockText string) (variables, files []string) {
	npm := []string{"npm_config_registry", "NPM_CONFIG_REGISTRY"}
	switch {
	case format == "yarn" && strings.Contains(lockText, "__metadata:"):
		return []string{"YARN_NPM_REGISTRY_SERVER"}, []string{".yarnrc.yml"}
	case format == "yarn":
		return append([]string{"YARN_REGISTRY"}, npm...), []string{".yarnrc", ".npmrc"}
	case format == "pnpm":
		return npm, []string{"pnpm-workspace.yaml", ".npmrc", "config.yaml"}
	}
	return npm, []string{".npmrc"}
}

// plainRegistries reads files: their scoped settings, and each file name's plain registry, the nearest folder first.
// The files of npm and pnpm that have another name count as .npmrc.
func plainRegistries(files []settingsFile, getenv func(string) string) (plain map[string]string, scoped []depslock.RegistrySetting, unreadable bool) {
	plain = map[string]string{}
	for _, file := range files {
		content, err := observed.ReadFile(file.path)
		if err != nil {
			code := system.ErrorCode(err)
			unreadable = unreadable || code != "ENOENT" && code != "ENOTDIR"
			continue
		}
		found, err := file.registryFile(strings.TrimPrefix(system.DecodeUTF8(content), "\uFEFF")).Settings(getenv)
		if err != nil {
			unreadable = true
			continue
		}
		name := filepath.Base(file.path)
		if file.kind == "rc" && name != ".yarnrc" {
			name = ".npmrc"
		}
		for _, setting := range found {
			if setting.Scope != "" {
				scoped = append(scoped, setting)
			} else if plain[name] == "" {
				plain[name] = setting.Address
			}
		}
	}
	return plain, scoped, unreadable
}

// configuredRegistries reads every settings file: a scope any of them gives a private registry is private.
func configuredRegistries(format, lockText, root, scanned string, getenv func(string) string) depslock.Registries {
	projectFiles, userFiles := settingsFiles(root, scanned, getenv)
	levels := []struct {
		files []settingsFile
		// format limits a level's plain registry to one package manager.
		format string
	}{{files: projectFiles}, {files: userFiles}, {pnpmGlobalFiles(root, getenv), "pnpm"},
		{files: npmGlobalFiles(root, userFiles, getenv)}}
	variables, names := defaultRegistrySources(format, lockText)
	var candidates []string
	for _, variable := range variables {
		candidates = append(candidates, getenv(variable))
	}
	var settings []depslock.RegistrySetting
	unreadable := false
	// A project's settings win over the user's and those over the machine's, and within each the manager's own file wins.
	for _, level := range levels {
		plain, scoped, failed := plainRegistries(level.files, getenv)
		settings = append(settings, scoped...)
		unreadable = unreadable || failed
		if level.format != "" && level.format != format {
			continue
		}
		for _, name := range names {
			candidates = append(candidates, plain[name])
		}
	}
	address := ""
	if first := slices.IndexFunc(candidates, func(candidate string) bool { return candidate != "" }); first >= 0 {
		address = candidates[first]
	}
	return depslock.RegistriesOf(address, settings, unreadable)
}
