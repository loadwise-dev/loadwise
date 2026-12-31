package authorship

import (
	"maps"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// Scripts and configurations that are named for producing files. Reading every
// source for a mention would find far more inputs than outputs.
var (
	generatorConfig = regexp.MustCompile(`(?i)^(?:buf\.gen[\w.-]*\.ya?ml|(?:[\w.-]*code[-_]?gen(?:erator)?[\w.-]*|openapi-ts\.config|openapi-config|orval\.config|kubb\.config)\.(?:[cm]?[jt]s|json|ya?ml)|graphql\.config\.(?:[cm]?[jt]s|json|ya?ml)|\.graphqlrc(?:\.(?:[cm]?[jt]s|json|ya?ml))?)$`)
	configWords     = []string{"codegen", "code_gen", "code-gen", "graphql", "buf.gen", "openapi", "orval", "kubb"}
	producerWords   = []string{
		"generat", "build", "bundle", "rollup", "webpack", "esbuild", "vite.", "gulpfile", "gruntfile", "update", "copy", "vendor", "sync",
		"download", "fetch", "import", "compile",
	}
)

// producerKind runs for every file of the project, so it compares plain text
// before it uses a pattern.
func producerKind(file string) (config, script bool) {
	name := strings.ToLower(path.Base(file))
	if slices.ContainsFunc(configWords, func(word string) bool { return strings.Contains(name, word) }) {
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
	// Folders that a generator fills.
	folders []outputPath
	// Endings such as ".query.ts" that a generator gives the files it writes next to authored ones.
	endings []outputPath
}

// producer is a file that may write others. A manifest does so through its scripts.
type producer struct {
	file             string
	config, manifest bool
}

// findWrittenFiles reads the producers on up to `workers` goroutines, so read must be safe for that.
func findWrittenFiles(inventory []string, read func(file string) string, workers int) *writtenFiles {
	producers := []producer{}
	seen := 0
	for _, file := range inventory {
		config, script := producerKind(file)
		manifest := path.Base(file) == "package.json"
		if !config && !manifest && !script || testTooling.MatchString(file) {
			continue
		}
		// A monorepo has more such scripts than the limit. Its manifests name their outputs outright, so all of them count.
		if script {
			seen++
		}
		if script && seen > maxProducers {
			continue
		}
		producers = append(producers, producer{file, config, manifest})
	}
	found := make([]*writtenFiles, len(producers))
	parallel.For(len(producers), workers, func(index int) {
		found[index] = producers[index].outputs(read(producers[index].file))
	})
	written := newWrittenFiles()
	for _, outputs := range found {
		written.addAll(outputs)
	}
	return written
}

func newWrittenFiles() *writtenFiles {
	return &writtenFiles{byName: make(map[string][]outputPath), directories: make(map[string][]string)}
}

// outputs are the files that the text of the producer says it writes.
func (from producer) outputs(text string) *writtenFiles {
	written, file := newWrittenFiles(), from.file
	if len(text) > maxProducerBytes {
		return written
	}
	if from.config {
		written.addEndings(file, text)
	}
	switch extension := path.Ext(file); {
	case from.manifest:
		written.add(file, commandOutputs(text))
		written.addFolders(file, commandFolders(text))
	case extension == ".sh":
		written.add(file, shellOutputs(text))
	case from.config && (extension == ".yml" || extension == ".yaml" || extension == ".graphqlrc"):
		written.add(file, yamlTargets(text))
		written.addFolders(file, yamlFolders(text))
	default:
		outputs := scriptOutputs(text, from.config)
		written.add(file, outputs)
		if from.config {
			written.addFolders(file, configFolders(text))
		} else if slices.ContainsFunc(outputs, func(name string) bool { return !strings.Contains(name, "/") }) {
			// Only bare output names need a directory from elsewhere in the script.
			written.directories[file] = quotedDirectories(text)
		}
	}
	return written
}

func (written *writtenFiles) addAll(other *writtenFiles) {
	for name, outputs := range other.byName {
		written.byName[name] = append(written.byName[name], outputs...)
	}
	maps.Copy(written.directories, other.directories)
	written.folders = append(written.folders, other.folders...)
	written.endings = append(written.endings, other.endings...)
}

func (written *writtenFiles) add(producer string, names []string) {
	for _, name := range names {
		base := path.Base(name)
		written.byName[base] = append(written.byName[base], outputPath{producer, name})
	}
}

func (written *writtenFiles) addFolders(producer string, names []string) {
	for _, name := range names {
		written.folders = append(written.folders, outputPath{producer, name})
	}
}

var besideEnding = regexp.MustCompile(`(?m)\bextension['"]?\s*:\s*['"]?(\.[\w-]+(?:\.[\w-]+)+)['"]?\s*,?\s*$`)

func (written *writtenFiles) addEndings(producer, text string) {
	if !besideSources.MatchString(text) {
		return
	}
	for _, match := range besideEnding.FindAllStringSubmatch(text, -1) {
		written.endings = append(written.endings, outputPath{producer, match[1]})
	}
}

func (written *writtenFiles) hasGeneratedEnding(file string) bool {
	return slices.ContainsFunc(written.endings, func(output outputPath) bool {
		folder := path.Dir(output.producer)
		return strings.HasSuffix(file, output.name) && (folder == "." || strings.HasPrefix(file, folder+"/"))
	})
}

// A generator that writes into its own folder, or into the root of the sources, shares it with authored files.
func (written *writtenFiles) inGeneratedFolder(file string) bool {
	return slices.ContainsFunc(written.folders, func(output outputPath) bool {
		if !strings.Contains("/"+file, "/"+path.Base(output.name)+"/") {
			return false
		}
		return slices.ContainsFunc(parentFolders(output.producer), func(base string) bool {
			folder := path.Join(base, output.name) + "/"
			return strings.HasPrefix(file, folder) && !strings.HasPrefix(output.producer, folder)
		})
	})
}

func (written *writtenFiles) include(file string) bool {
	if written.inGeneratedFolder(file) || written.hasGeneratedEnding(file) {
		return true
	}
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

// scriptOutputs lists the script paths a producer writes. A path that it mentions as an input first is an authored
// file: a version bump edits it in place, and a packaging script copies it out under the same name. A path that a task
// writes first and a later task reads is an intermediate result.
func scriptOutputs(text string, config bool) []string {
	outputs := []string{}
	// Both quotedScript and joinedOutputs require a JS or TS extension, including .mjs, .cts and JSX.
	if !strings.Contains(text, "js") && !strings.Contains(text, "ts") {
		return outputs
	}
	inputs := make(map[string]bool)
	for _, read := range readVariable.FindAllStringSubmatch(text, -1) {
		inputs[read[1]] = true
	}
	generates := config && strings.Contains(text, "generates")
	written := make(map[string]int)
	for _, match := range quotedScript.FindAllStringSubmatchIndex(text, -1) {
		name := path.Clean(text[match[2]:match[3]])
		before := text[max(0, match[0]-contextBytes):match[0]]
		end, seen := written[name]
		switch {
		case writesPath(before, text[match[1]:], generates, inputs):
			if !inputs[name] {
				outputs = append(outputs, name)
				written[name] = match[1]
			}
		case !seen || !strings.Contains(text[end:match[0]], "}"):
			inputs[name] = true
		}
	}
	if strings.Contains(text, "concat(") || strings.Contains(text, "filename") {
		outputs = append(outputs, joinedOutputs(text)...)
	}
	return slices.DeleteFunc(outputs, func(name string) bool { return inputs[name] })
}

var (
	joinedName   = regexp.MustCompile("\\bconcat\\(\\s*['\"`]([\\w@.-]+\\.[cm]?js)['\"`]")
	streamedTo   = regexp.MustCompile("\\bdest\\(\\s*['\"`]([\\w@./-]+)['\"`]")
	packedOutput = regexp.MustCompile(`\boutput\s*:\s*\{[^{}]*\}`)
	packedName   = regexp.MustCompile("\\bfilename\\s*:\\s*['\"`]([\\w@./-]+\\.[cm]?js)['\"`]")
	packedFolder = regexp.MustCompile("\\bpath\\s*:[^\\n]*['\"`]([\\w@./-]+)/?['\"`]\\s*\\)?\\s*,?\\s*\\n")
	taskTargets  = regexp.MustCompile(`\bfiles\s*:\s*\{(?:[^{}]*,)?\s*$`)
)

// joinedOutputs reads a gulp pipeline or a webpack configuration, which name the written file and its folder apart.
func joinedOutputs(text string) []string {
	outputs := []string{}
	for _, name := range joinedName.FindAllStringSubmatchIndex(text, -1) {
		if folder := streamedTo.FindStringSubmatch(text[name[1]:]); folder != nil {
			outputs = append(outputs, path.Join(folder[1], text[name[2]:name[3]]))
		}
	}
	for _, object := range packedOutput.FindAllString(text, -1) {
		name, folder := packedName.FindStringSubmatch(object), packedFolder.FindStringSubmatch(object)
		if name != nil && folder != nil {
			outputs = append(outputs, path.Join(folder[1], name[1]))
		}
	}
	return outputs
}

func writesPath(before, after string, generates bool, inputs map[string]bool) bool {
	if generates && objectKey.MatchString(after) && !strings.HasSuffix(strings.TrimSpace(before), "?") {
		return true
	}
	if scratchFolder.MatchString(before) {
		return false
	}
	if objectKey.MatchString(after) && taskTargets.MatchString(before) {
		return true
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

// A command that names a generator and the folder it fills.
var (
	generatorCommand = regexp.MustCompile(`(?i)\b(?:openapi|swagger|oapi|codegen|protoc|graphql|gql|grpc|orval|kubb|typegen|generate)`)
	folderOption     = regexp.MustCompile(`\s(?:-o|--output|--out|--output-dir|--out-dir|--(?:ts|js|es|ts_proto|grpc-web|connect-es)_out)[ =](?:\\")?(?:[\w,=]+:)?((?:\.{0,2}/)?(?:[\w@.-]+/)*[\w@.-]+)/?(?:[\s"\\]|$)`)
	configFolder     = regexp.MustCompile("(?:\\boutput|\\bout|\\bpath|\\btarget|\\bschemas|[oO]utputDir|[oO]utputPath|\\bdir)['\"]?\\s*:\\s*['\"`]([\\w@./-]+)['\"`]|['\"`]([\\w@./-]+/)['\"`]\\s*:\\s*\\{")
	yamlFolder       = regexp.MustCompile(`(?m)^\s*(?:-\s*)?(?:out:\s*['"]?([\w@./-]+)|([\w@./-]+/)\s*:)['"]?\s*$`)
	sharedFolder     = regexp.MustCompile(`(?i)^(?:src|lib|app|apps|packages|server|client|frontend|web|common|shared|modules|components|pages|features|utils|services|api|\.{0,2})$`)
)

func ownFolders(matches [][]string) []string {
	folders := []string{}
	for _, match := range matches {
		folder := path.Clean(strings.Join(match[1:], ""))
		if path.Ext(folder) == "" && !sharedFolder.MatchString(path.Base(folder)) {
			folders = append(folders, folder)
		}
	}
	return folders
}

func commandFolders(manifest string) []string {
	folders := []string{}
	for line := range strings.Lines(manifest) {
		for _, command := range strings.FieldsFunc(line, func(char rune) bool { return char == '&' || char == '|' || char == ';' }) {
			if generatorCommand.MatchString(command) {
				folders = append(folders, ownFolders(folderOption.FindAllStringSubmatch(command, -1))...)
			}
		}
	}
	return folders
}

// These presets put each output next to an authored file.
var besideSources = regexp.MustCompile(`near-operation-file|graphql-modules`)

func configFolders(text string) []string {
	if besideSources.MatchString(text) {
		return nil
	}
	return ownFolders(configFolder.FindAllStringSubmatch(text, -1))
}

func yamlFolders(text string) []string { return ownFolders(yamlFolder.FindAllStringSubmatch(text, -1)) }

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
