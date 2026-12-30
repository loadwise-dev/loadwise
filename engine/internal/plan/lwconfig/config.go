package lwconfig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// ConfigFileName is the project config Loadwise reads from the scanned folder.
const ConfigFileName = "loadwise.config.json"

// JSONCConfigFileName is read only when it is the folder's sole config.
const JSONCConfigFileName = "loadwise.config.jsonc"

const maxInheritanceFiles = 32
const maxEditorPolicyBytes = 256 * 1024

var unsafeExtends = regexp.MustCompile(`^(?:[\w+.-]+:|[/\\])|\x00`)

// Loaded is LoadedConfig of lib/shared/types/settings.ts: one file of an extends chain, validated. Config is the
// file's object with the sections a child inherits (checkers, performance, maintainability, security, accessibility)
// filled in from its parent.
type Loaded struct {
	Filename  string
	Directory string
	Config    *rule.Object
	Parent    *Loaded
	// DeclarativeRules are the rule-pack rules of the chain; nil when no file in it names a rule pack.
	DeclarativeRules []DeclarativeImportRule
}

type configSource struct {
	filename   string
	directory  string
	config     *rule.Object
	packPaths  []string
	parentPath string
}

// extname is path.extname.
func extname(filename string) string {
	base := filepath.Base(filename)
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 {
		return ""
	}
	return base[dot:]
}

func parseConfigSource(filename, source string) (*configSource, error) {
	text := strings.TrimPrefix(source, "\uFEFF")
	jsonc := strings.ToLower(extname(filename)) == ".jsonc"
	contents := text
	if jsonc {
		masked, err := template.MaskJsonComments(filename, text)
		if err != nil {
			return nil, newError(err.Error())
		}
		contents = masked
	}
	parsed, err := parseJSON(contents)
	if err != nil {
		format := "JSON"
		if jsonc {
			format = "JSONC"
		}
		return nil, newError(template.JsoncSyntaxError(filename, contents, err.Error(), format).Error())
	}
	if err := orm.RejectDuplicateKeys(contents, "config key"); err != nil {
		return nil, newError("Invalid " + filename + ": " + err.Error())
	}
	config, isObject := asObject(ordered(parsed))
	if !isObject {
		return nil, newError("Invalid " + filename + ": expected a JSON object.")
	}
	var packPaths any = []any{}
	if hasOwn(config, "rulePacks") {
		packPaths = get(config, "rulePacks")
	}
	problems := []string{}
	if !stringList(packPaths, "rulePacks", &problems) {
		return nil, newError("Invalid " + filename + ": " + problems[0])
	}
	directory := filepath.Dir(filename)
	requested, isString := get(config, "extends").(string)
	if hasOwn(config, "extends") && (!isString || requested == "" || requested != jsTrim(requested) ||
		strings.ContainsAny(requested, "\r\n") || unsafeExtends.MatchString(requested)) {
		return nil, newError("Invalid " + filename + ": extends must name a relative local configuration file.")
	}
	parentPath := ""
	if isString {
		parentPath = resolvePath(directory, system.NormalizeSlashes(requested))
	}
	return &configSource{filename, directory, config, stringsOf(packPaths), parentPath}, nil
}

func stringsOf(value any) []string {
	items, _ := value.([]any)
	texts := make([]string, len(items))
	for index, item := range items {
		texts[index], _ = item.(string)
	}
	return texts
}

// knownRuleSet is a Set of rule ids that remembers its insertion order, which "did you mean" suggestions follow.
type knownRuleSet struct {
	order []string
	has   map[string]bool
}

func newKnownRules(declarative []DeclarativeImportRule) *knownRuleSet {
	set := &knownRuleSet{has: map[string]bool{}}
	for _, ruleID := range registry().ConfiguredRuleIDs {
		set.add(ruleID)
	}
	for _, packRule := range declarative {
		set.add(packRule.RuleID)
	}
	return set
}

func (s *knownRuleSet) add(ruleID string) {
	if !s.has[ruleID] {
		s.has[ruleID] = true
		s.order = append(s.order, ruleID)
	}
}

func validatedConfig(source *configSource, known *knownRuleSet, declarative []DeclarativeImportRule, parent *Loaded) (*Loaded, error) {
	if parent != nil {
		for _, packRule := range parent.DeclarativeRules {
			known.add(packRule.RuleID)
		}
	}
	for _, packRule := range declarative {
		if known.has[packRule.RuleID] {
			return nil, newError(source.filename + ": duplicate inherited rule ID " + packRule.RuleID + ".")
		}
		known.add(packRule.RuleID)
	}
	if err := validateConfig(source.config, source.filename, known); err != nil {
		return nil, err
	}
	loaded := &Loaded{Filename: source.filename, Directory: source.directory, Config: source.config}
	if parent == nil {
		loaded.DeclarativeRules = declarative
		return loaded, nil
	}
	config := source.config.Clone()
	for _, section := range []string{"checkers", "performance", "maintainability", "security", "accessibility"} {
		if !hasOwn(config, section) {
			if inherited, present := parent.Config.Get(section); present {
				config.Set(section, inherited)
			}
		}
	}
	loaded.Config = config
	loaded.Parent = parent
	if parent.DeclarativeRules != nil || declarative != nil {
		loaded.DeclarativeRules = append(append([]DeclarativeImportRule{}, parent.DeclarativeRules...), declarative...)
	}
	return loaded, nil
}

func parseLocalConfig(parsed *configSource, parent *Loaded) (*Loaded, error) {
	known := newKnownRules(nil)
	var declarative []DeclarativeImportRule
	if len(parsed.packPaths) > 0 {
		rules, err := loadRulePacks(parsed.directory, parsed.packPaths, known.has)
		if err != nil {
			return nil, err
		}
		declarative = rules
	}
	return validatedConfig(parsed, known, declarative, parent)
}

// ParseConfigFile is parseConfigFile: one config file's text, validated alone (its extends is not followed).
func ParseConfigFile(filename, source string) (*Loaded, error) {
	parsed, err := parseConfigSource(filename, source)
	if err != nil {
		return nil, err
	}
	return parseLocalConfig(parsed, nil)
}

// readConfigFile is fs.readFileSync(filename, 'utf8') with Node's error text, except for what the user mistook for a file.
func readConfigFile(filename string) (string, error) {
	contents, err := observed.ReadFile(filename)
	if err == nil {
		return string(contents), nil
	}
	// A path below a file is ENOENT on Windows and ENOTDIR elsewhere.
	if errors.Is(err, fs.ErrNotExist) || system.ErrorCode(err) == "ENOTDIR" {
		return "", newError("Cannot find config file " + filename)
	}
	if info, statErr := observed.Stat(filename); statErr == nil && info.IsDir() {
		return "", usageError("The Loadwise config path is a folder: " + filename + ". Name a JSON config file, such as loadwise.config.json.")
	}
	if problem := system.ReadProblem(err); problem != "" {
		return "", usageError("Cannot read the config file " + filename + ": " + problem)
	}
	return "", newError(err.Error())
}

func realpath(filename string) string {
	if real, err := jsRealpath(filename); err == nil {
		return real
	}
	return filename
}

// jsRealpath is fs.realpathSync: it resolves links component by component and, unlike filepath.EvalSymlinks on
// Windows, keeps the case and 8.3 short names of the path as written.
func jsRealpath(filename string) (string, error) {
	return resolveLinks(filename, 0)
}

func resolveLinks(filename string, depth int) (string, error) {
	if depth > 40 {
		return "", errors.New("ELOOP: too many symbolic links encountered, realpath '" + filename + "'")
	}
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return "", err
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(filepath.Separator)
	for _, part := range strings.Split(absolute[len(volume):], string(filepath.Separator)) {
		if part == "" {
			continue
		}
		next := filepath.Join(current, part)
		info, err := observed.Lstat(next)
		if err != nil {
			return "", err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			current = next
			continue
		}
		target, err := observed.Readlink(next)
		if err != nil {
			current = next
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(current, target)
		}
		if current, err = resolveLinks(target, depth+1); err != nil {
			return "", err
		}
	}
	return current, nil
}

type chainState struct {
	visited []string
	// editorRoot is set for an editor scan, where an inherited config must stay inside the project.
	editorRoot func() string
}

func (s *chainState) record(identity, filename string) error {
	key := system.FileKey(identity)
	for _, seen := range s.visited {
		if seen == key {
			return newError("Circular config inheritance at " + filename + ".")
		}
	}
	if len(s.visited) >= maxInheritanceFiles {
		return newError("Config inheritance exceeds " + strconv.Itoa(maxInheritanceFiles) + " files at " + filename + ".")
	}
	s.visited = append(s.visited, key)
	return nil
}

func (s *chainState) load(filename string) (*Loaded, error) {
	identity := ""
	var source string
	if len(s.visited) > 0 && s.editorRoot != nil {
		if _, err := observed.Stat(filename); err != nil {
			return nil, newError("Cannot find config file " + filename)
		}
		identity = realpath(filename)
		if !system.IsPathInsideOrEqual(s.editorRoot(), identity) {
			return nil, newError("Inherited config is outside the editor project: " + filename)
		}
		contents, err := readInheritedEditorConfig(identity)
		if err != nil {
			return nil, err
		}
		source = contents
	} else {
		contents, err := readConfigFile(filename)
		if err != nil {
			return nil, err
		}
		source = contents
	}
	parsed, err := parseConfigSource(filename, source)
	if err != nil {
		return nil, err
	}
	if parsed.parentPath != "" || len(s.visited) > 0 {
		if identity == "" {
			identity = realpath(filename)
		}
		if err := s.record(identity, filename); err != nil {
			return nil, err
		}
	}
	var parent *Loaded
	if parsed.parentPath != "" {
		if parent, err = s.load(parsed.parentPath); err != nil {
			return nil, err
		}
	}
	return parseLocalConfig(parsed, parent)
}

func readInheritedEditorConfig(identity string) (string, error) {
	info, err := observed.Lstat(identity)
	if err != nil || !info.Mode().IsRegular() {
		return "", newError("Cannot read inherited config file " + identity)
	}
	tooLarge := newError("Inherited editor config exceeds the limit of 256 KiB: " + identity)
	if info.Size() > maxEditorPolicyBytes {
		return "", tooLarge
	}
	contents, err := observed.ReadFile(identity)
	if err != nil {
		return "", newError(err.Error())
	}
	if len(contents) > maxEditorPolicyBytes {
		return "", tooLarge
	}
	return string(contents), nil
}

// editorPolicyRoot is the nearest folder above the project holding .git, or the project itself.
func editorPolicyRoot(directory string) string {
	root := realpath(directory)
	for candidate := root; ; candidate = filepath.Dir(candidate) {
		if _, err := observed.Lstat(filepath.Join(candidate, ".git")); err == nil {
			return candidate
		}
		if candidate == filepath.Dir(candidate) {
			return root
		}
	}
}

func isFile(filename string) bool {
	info, err := observed.Stat(filename)
	return err == nil && info.Mode().IsRegular()
}

// ProjectConfigFile is loadwise.config.json in the folder, or loadwise.config.jsonc when it is the only one; "" when
// there is none.
func ProjectConfigFile(directory string) string {
	for _, name := range []string{ConfigFileName, JSONCConfigFileName} {
		if filename := filepath.Join(directory, name); isFile(filename) {
			return filename
		}
	}
	return ""
}

// LoadConfig is loadConfig of lib/shared/config.ts: the explicit file (resolved against cwd) or the project's own
// config, with its extends chain. It returns nil without an error when the folder has no config.
func LoadConfig(directory string, explicit *string, cwd string, getenv func(string) string) (*Loaded, error) {
	if explicit != nil && jsTrim(*explicit) == "" {
		return nil, usageError("Expected a configuration file path.")
	}
	filename := ""
	if explicit == nil {
		filename = ProjectConfigFile(directory)
	} else {
		filename = resolvePath(cwd, *explicit)
	}
	if filename == "" {
		return nil, nil
	}
	state := &chainState{}
	if getenv(editorScanVariable) == "1" {
		root := ""
		state.editorRoot = func() string {
			if root == "" {
				root = editorPolicyRoot(directory)
			}
			return root
		}
	}
	return state.load(filename)
}

// resolvePath is path.resolve(base, target) for a target that may already be absolute.
func resolvePath(base, target string) string {
	if !filepath.IsAbs(target) {
		target = filepath.Join(base, target)
	}
	return filepath.Clean(target)
}
