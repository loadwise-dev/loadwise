package authorship

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Scripts and configurations that are named for producing files. Reading every
// source for a mention would find far more inputs than outputs.
var (
	generatorConfig = regexp.MustCompile(`(?i)^(?:[\w.-]*codegen[\w.-]*\.(?:[cm]?[jt]s|json|ya?ml)|graphql\.config\.(?:[cm]?[jt]s|json|ya?ml)|\.graphqlrc(?:\.(?:[cm]?[jt]s|json|ya?ml))?)$`)
	producerWords   = []string{
		"generat", "build", "bundle", "rollup", "webpack", "esbuild", "vite.", "gulpfile", "gruntfile", "update", "copy", "vendor", "sync",
		"download", "fetch", "import", "compile",
	}
)

// producerKind runs for every file of the project, so it compares plain text
// before it uses a pattern.
func producerKind(file string) (config, script bool) {
	name := strings.ToLower(path.Base(file))
	if strings.Contains(name, "codegen") || strings.Contains(name, "graphql") {
		config = generatorConfig.MatchString(name)
	}
	extension := path.Ext(name)
	if extension == ".sh" {
		return config, shellGenerator.MatchString(name)
	}
	if !isPlainScript(name) && extension != ".ts" && extension != ".mts" && extension != ".cts" {
		return config, false
	}
	stem := name[:len(name)-len(extension)+1]
	return config, slices.ContainsFunc(producerWords, func(word string) bool { return strings.Contains(stem, word) })
}

var (
	shellGenerator = regexp.MustCompile(`generat|(?:^|[-_.])gen(?:[-_.])`)
	shellWrite     = regexp.MustCompile(`(?m)(?:>>?|\btouch)[ \t]+["']?((?:[\w@.-]+/)+[\w@.-]+\.[cm]?[jt]sx?)\b`)
)

func shellOutputs(script string) []string {
	outputs := []string{}
	for _, match := range shellWrite.FindAllStringSubmatch(script, -1) {
		outputs = append(outputs, path.Clean(match[1]))
	}
	return outputs
}

// A test of a generator writes the same names into a scratch folder.
var testTooling = regexp.MustCompile(`(?i)(?:^|/)_*(?:tests?|specs?|e2e|fixtures?|mocks?|examples?)_*/|[.-](?:test|spec)\.`)

const (
	maxProducers     = 400
	maxProducerBytes = 128 * 1024
)

// An output path is relative to the producer's folder or one of its parents,
// because scripts usually run from a package or repository root.
type outputPath struct{ producer, name string }

type writtenFiles struct {
	byName      map[string][]outputPath
	directories map[string][]string
}

func findWrittenFiles(inventory []string, read func(file string) string) *writtenFiles {
	written := &writtenFiles{byName: make(map[string][]outputPath), directories: make(map[string][]string)}
	seen := 0
	for _, file := range inventory {
		config, script := producerKind(file)
		manifest := path.Base(file) == "package.json"
		if !config && !manifest && !script || testTooling.MatchString(file) {
			continue
		}
		if seen++; seen > maxProducers {
			break
		}
		text := read(file)
		if len(text) > maxProducerBytes {
			continue
		}
		switch extension := path.Ext(file); {
		case manifest:
			written.add(file, commandOutputs(text))
		case extension == ".sh":
			written.add(file, shellOutputs(text))
		case config && (extension == ".yml" || extension == ".yaml" || extension == ".graphqlrc"):
			written.add(file, yamlTargets(text))
		default:
			written.add(file, scriptOutputs(text, config))
			if !config {
				written.directories[file] = quotedDirectories(text)
			}
		}
	}
	return written
}

func (written *writtenFiles) add(producer string, names []string) {
	for _, name := range names {
		base := path.Base(name)
		written.byName[base] = append(written.byName[base], outputPath{producer, name})
	}
}

func (written *writtenFiles) include(file string) bool {
	for _, output := range written.byName[path.Base(file)] {
		if output.producer == file {
			continue
		}
		bases := parentFolders(output.producer)
		folders, isScript := written.directories[output.producer]
		// A script joins a bare name with a folder it names elsewhere.
		if !isScript || strings.Contains(output.name, "/") {
			folders = []string{""}
		}
		for _, folder := range folders {
			if resolvesFrom(bases, path.Join(folder, output.name), file) {
				return true
			}
		}
	}
	return false
}

func parentFolders(file string) []string {
	folders := []string{}
	for folder := path.Dir(file); ; folder = path.Dir(folder) {
		folders = append(folders, folder)
		if folder == "." || folder == "/" {
			return folders
		}
	}
}

func resolvesFrom(folders []string, name, file string) bool {
	for _, folder := range folders {
		if path.Join(folder, name) == file {
			return true
		}
	}
	return false
}

var (
	quotedScript    = regexp.MustCompile("['\"`]((?:[\\w@.$-]+/|\\.{1,2}/)*[\\w@.$-]+\\.[cm]?[jt]sx?)['\"`]")
	quotedDirectory = regexp.MustCompile("['\"`]((?:\\.{0,2}/)?(?:[\\w@.-]+/)*[\\w@.-]+)/?['\"`]")
	objectKey       = regexp.MustCompile(`^\s*\]?\s*:`)
	propertyBefore  = regexp.MustCompile(`([\w$]+)['"]?\s*[:=]\s*(?:(?:await\s+)?(?:new URL|[\w$]+(?:\.[\w$]+)*)\(\s*(?:[\w$.]+(?:\([\w$.]*\))?\s*,\s*(?:['"][\w./-]*['"]\s*,\s*)*)?)?$`)
	outputName      = regexp.MustCompile(`(?i)^(?:[\w$]*[_$]|[a-z][\w$]*)?(?:out|output|outfile|dest|destination|target)_?(?:file|path|name|filename)?$`)
	inputName       = regexp.MustCompile(`(?i)(?:schema|document|source|src|input|entry|template|mutator|fetcher|mapper|func|path|require|import|ignore|exclude|include|config|preset|plugin|loader|test|setup)s?$`)
	writeCall       = regexp.MustCompile(`(?:writeFile|writeFileSync|outputFile|outputFileSync|createWriteStream|Bun\.write|writeTextFile|writeTextFileSync)\(\s*(?:[\w$.]+\(\s*(?:[\w$.]+(?:\([\w$.]*\))?\s*,\s*(?:['"][\w./-]*['"]\s*,\s*)*)?)?$`)
	copyCall        = regexp.MustCompile(`(?:copyFile|copyFileSync|copySync|cpSync|\bcopy|\bcp)\((?:[^()]|\([^()]*\))*,\s*(?:[\w$.]+\(\s*(?:[\w$.]+\s*,\s*(?:['"][\w./-]*['"]\s*,\s*)*)?)?$`)
	readVariable    = regexp.MustCompile(`(?:readFile|readFileSync|readTextFile)\(\s*([\w$]+)`)
	scratchFolder   = regexp.MustCompile(`(?i)te?mp\w*\s*,[^,]*$`)
	rollupOutput    = regexp.MustCompile(`\boutput\s*:\s*(?:\[\s*)?\{[^{}]*$`)
)

const contextBytes = 200

// scriptOutputs lists the script paths a producer writes. A path that it also
// mentions as an input is an authored file: a version bump edits it in place,
// and a packaging script copies it out under the same name.
func scriptOutputs(text string, config bool) []string {
	outputs := []string{}
	inputs := make(map[string]bool)
	for _, read := range readVariable.FindAllStringSubmatch(text, -1) {
		inputs[read[1]] = true
	}
	generates := config && strings.Contains(text, "generates")
	for _, match := range quotedScript.FindAllStringSubmatchIndex(text, -1) {
		name := path.Clean(text[match[2]:match[3]])
		before := text[max(0, match[0]-contextBytes):match[0]]
		if writesPath(before, text[match[1]:], generates, inputs) {
			outputs = append(outputs, name)
		} else {
			inputs[name] = true
		}
	}
	return slices.DeleteFunc(outputs, func(name string) bool { return inputs[name] })
}

func writesPath(before, after string, generates bool, inputs map[string]bool) bool {
	if generates && objectKey.MatchString(after) && !strings.HasSuffix(strings.TrimSpace(before), "?") {
		return true
	}
	if scratchFolder.MatchString(before) {
		return false
	}
	if writeCall.MatchString(before) || copyCall.MatchString(before) {
		return true
	}
	property := propertyBefore.FindStringSubmatch(before)
	if property == nil || inputs[property[1]] {
		return false
	}
	if outputName.MatchString(property[1]) || property[1] == "file" && rollupOutput.MatchString(before) {
		return true
	}
	return generates && !inputName.MatchString(property[1])
}

func quotedDirectories(text string) []string {
	folders := []string{}
	for _, match := range quotedDirectory.FindAllStringSubmatch(text, -1) {
		if path.Ext(match[1]) == "" || strings.HasSuffix(match[1], "..") {
			folders = append(folders, match[1])
		}
	}
	return folders
}

var commandOutput = regexp.MustCompile(`(?:\s(?:-o|--out|--output|--out-?file)[ =]|\s>\s*)(?:\\")?([\w@./-]+\.[cm]?[jt]sx?)\b`)

func commandOutputs(manifest string) []string {
	outputs := []string{}
	for _, match := range commandOutput.FindAllStringSubmatch(manifest, -1) {
		outputs = append(outputs, match[1])
	}
	return outputs
}

var yamlTarget = regexp.MustCompile(`^\s+['"]?([\w@./-]+\.[cm]?[jt]sx?)['"]?\s*:\s*$`)

func yamlTargets(text string) []string {
	outputs := []string{}
	generates, indent := false, 0
	for line := range strings.Lines(text) {
		content := strings.TrimLeft(line, " ")
		if strings.TrimSpace(content) == "" || content[0] == '#' {
			continue
		}
		depth := len(line) - len(content)
		if strings.HasPrefix(content, "generates:") {
			generates, indent = true, depth
			continue
		}
		if generates && depth <= indent {
			generates = false
		}
		if match := yamlTarget.FindStringSubmatch(strings.TrimRight(line, "\r\n")); generates && match != nil {
			outputs = append(outputs, match[1])
		}
	}
	return outputs
}
