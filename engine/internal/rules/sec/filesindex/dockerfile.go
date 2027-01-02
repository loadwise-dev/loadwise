package filesindex

import (
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const languageSuffix = `(?:[cm]?[jt]sx?|py|rb|go|rs|java|kt|php|sh|ps1)`

var (
	dockerfileName = jsre.MustCompile(`^(?:.+\.)?Dockerfile(?:\..+)?$`, "i")
	// nonDockerfileExtension: `Dockerfile.md` or `dockerfile.test.ts` is documentation or a test about a Dockerfile,
	// and `Dockerfile.dockerignore` is its ignore file.
	nonDockerfileExtension = jsre.MustCompile(`\.(?:md|mdx|txt|rst|adoc|html?|css|json|ya?ml|toml|ini|xml|dockerignore|(?:test|spec)\.`+languageSuffix+`)$`, "i")
	// languageExtension: per-language Dockerfiles are `Dockerfile.go`, while `dockerfile.py` can also be a script.
	languageExtension = jsre.MustCompile(`\.`+languageSuffix+`$`, "i")
	// pythonImport: Python's `from module import name` reads as a FROM instruction.
	pythonImport    = jsre.MustCompile(`^\S+\s+import\b`, "i")
	developmentName = jsre.MustCompile(`(?:^|[._-])(?:dev|development|test|ci|local|toolchain)(?:[._-]|$)`, "i")
)

// developmentFolderWords: `dev` is not here, a folder such as dev-gateway can still hold an image that is deployed.
var developmentFolderWords = jskit.NewSet(
	"test",
	"tests",
	"e2e",
	"devcontainer",
	"fake",
	"fixtures",
	"sandbox",
	"playwright",
	"scanner",
)

const (
	developmentReason = "Development or test image."
	// privilegeDroppingReason: official server images whose entrypoint starts as root only to prepare data.
	privilegeDroppingReason = "The official image starts as root and its entrypoint drops privileges to the service account; confirm the process does."
	gitpodReason            = "The Gitpod workspace base image runs as the non-root gitpod user."
	privilegeDropReason     = "The image installs a privilege-dropping tool and has an ENTRYPOINT; confirm the entrypoint drops root before starting the service."
	lockfileFallbackReason  = "The install runs only in the else branch of a package-lock.json test, as a fallback when the lockfile is missing."
	debugSentinelReason     = "This build-stage argument resembles a debug placeholder. Verify the deployed secret is supplied separately."
)

var (
	nonRootImage           = jsre.MustCompile(`nonroot|unprivileged|rootless`, "i")
	privilegeDroppingImage = jsre.MustCompile(`^(?:postgres|mysql|mariadb|mongo|redis)$`, "i")
	gitpodWorkspaceImage   = jsre.MustCompile(`^gitpod\/workspace`, "i")
	// rootByDefaultImage: official Docker Hub images that run as root until a Dockerfile says otherwise. Images with
	// an account of their own (databases, vendor images) are left out.
	rootByDefaultImage = jsre.MustCompile(`^(?:docker\.io\/(?:library\/)?)?(?:node|alpine|ubuntu|debian|python|golang|ruby|caddy|openjdk|eclipse-temurin|amazoncorretto|busybox)(?::|@|$)`, "i")
	// selfStartingImage: its own command already runs a server, which keeps the image's account.
	selfStartingImage = jsre.MustCompile(`(?:^|\/)caddy(?::|@|$)`, "i")
	// accountSwitch is a tool or `su` call with which a start command leaves root.
	accountSwitch = jsre.MustCompile(`\b(?:gosu|su-exec|setpriv|runuser|sudo|setuidgid|s6-setuidgid|s6-overlay)\b|(?:^|[;&|"'\[]\s*)su\s`, "")
	// unreadStart is a start command that can leave root where this file does not show it: a shell script or init, or
	// a server such as nginx whose master hands requests to workers of another account.
	unreadStart = jsre.MustCompile(`\.(?:ba)?sh(?=[\s"',;\]]|$)|entrypoint|\/(?:init|start|run)(?=[\s"',;\]]|$)|\b(?:nginx|openresty|httpd|apache2|apachectl|php-fpm|supervisord|haproxy|sshd|crond)`, "i")
	// developmentCommand starts a watcher or development server.
	developmentCommand = jsre.MustCompile(`(?:^|[\s"':])(?:dev|develop|development|watch|--watch|nodemon|ts-node-dev)(?=[\s"',\]:]|$)`, "")
	developmentMode    = jsre.MustCompile(`\bNODE_ENV(?:=|\s+)["']?development\b`, "")
	// runtimeSecretFile is narrower than secretFile: `.env.production` and `.pem` files often hold public values.
	runtimeSecretFile = jsre.MustCompile(`^(?:\.env|id_(?:rsa|dsa|ecdsa|ed25519))$`, "")
	privilegeDropTool = jsre.MustCompile(`\b(?:gosu|su-exec|setpriv)\b`, "")
	secretFile        = jsre.MustCompile(`^(?:\.env(?:\..+)?|id_(?:rsa|dsa|ecdsa|ed25519)|.+\.(?:key|p12|pfx)|.*(?:priv|key|secret).*\.pem)$`, "i")
	templateEnvFile   = jsre.MustCompile(`^\.env\.(?:example|sample|template|dist)$`, "i")
	// publicKeyNamePart is the public-key part of a `.pem` name: `pubkey`, `jwt-public-key` or `rsa_public_key`.
	publicKeyNamePart = jsre.MustCompile(`(?:^|[._-])pub(?:lic)?(?:[._-]?key)?(?=[._-])`, "gi")
	privateNameWord   = jsre.MustCompile(`priv|key|secret`, "i")
	dockerKeyValue    = jsre.MustCompile(`(?<![\w.])[\d.]*([A-Za-z_][\w.]*)=("[^"]*"|'[^']*'|\S*)`, "g")
	debugSentinel     = jsre.MustCompile(`^(?:deadbeef|cafebabe|feedface|baadf00d)$`, "i")

	folderWordSeparator = jsre.MustCompile(`[._-]+`, "")
	dockerWhitespace    = jsre.MustCompile(`\s+`, "")
	rootUserName        = jsre.MustCompile(`^(?:root|0)$`, "i")
	quotedAssignment    = jsre.MustCompile(`^(["'])(.*)\1$`, "")
	legacyEnvAssignment = jsre.MustCompile(`^[A-Za-z_][\w.]*=`, "")
	fromOperand         = jsre.MustCompile(`(?:^|\s)--from=`, "")
	leadingFlags        = jsre.MustCompile(`^(?:--\S+\s+)*`, "")
	checksumFlag        = jsre.MustCompile(`(?:^|\s)--checksum=`, "")
	remoteUrl           = jsre.MustCompile(`^https?:\/\/`, "i")

	heredocCommand  = jsre.MustCompile(`^(?:COPY|ADD|RUN)\s`, "i")
	shellWord       = jsre.MustCompile(`(?:[^\s"'\\]|\\.|"(?:[^"\\]|\\.)*"|'[^']*')+`, "g")
	bareHeredoc     = jsre.MustCompile(`^\d*<<$`, "")
	heredocMarker   = jsre.MustCompile(`^\d*<<(-?)([^<]+)$`, "")
	heredocName     = jsre.MustCompile(`'([^']*)'|"((?:[^"\\]|\\.)*)"|\\(.)`, "g")
	heredocEscape   = jsre.MustCompile(`\\(["\\$])`, "g")
	leadingTabs     = jsre.MustCompile(`^\t+`, "")
	directiveLine   = jsre.MustCompile(`^#\s*(syntax|escape|check)\s*=\s*(\S.*)$`, "i")
	instructionWord = jsre.MustCompile(`^\w+`, "")
)

// A COPY or bind mount that names the npm lockfile.
var (
	lockfileSource = jsre.MustCompile(`(?:^|[\s/"=,[])(?:package-lock\.json|npm-shrinkwrap\.json)(?=[\s",\]]|$)`, "")
	// lockfileGlob is the usual `package*.json` glob, which copies package-lock.json only when one exists.
	lockfileGlob = jsre.MustCompile(`(?:^|[\s/"=,[])package\*(?:\.json)?(?=[\s",\]]|$)`, "")
	// lockfileGlobBeside is that glob on the Dockerfile's own folder, where the lockfile is known to exist.
	lockfileGlobBeside = jsre.MustCompile(`(?:^|[\s",[])(?:\.\/)?package\*(?:\.json)?(?=[\s",\]]|$)`, "")
	lockfileName       = jsre.MustCompile(`^(?:package-lock|npm-shrinkwrap)\.json$`, "")
	lockfileMount      = jsre.MustCompile(`(?:target|dst|destination)=([^\s,]*(?:package-lock|npm-shrinkwrap)\.json)`, "")
	lockfileRemoval    = jsre.MustCompile(`\brm\s[^;&|\n]*(?:package-lock|npm-shrinkwrap)\.json`, "")
	folderChange       = jsre.MustCompile(`^\s*cd\s+(\S+)\s*$`, "")
	npmPrefix          = jsre.MustCompile(`\s(?:--prefix|-C)[\s=]+(\S+)`, "")
	bracedVariable     = jsre.MustCompile(`\$\{(\w+)\}`, "g")
)

// The npm install pattern runs on one simple command at a time (see simpleCommands), in which quoted text has become
// the placeholder word `_`, so it needs no separators or quotes.
const (
	// npmAssignment is `NAME=value` before the command.
	npmAssignment = `[A-Za-z_]\w*=\S*\s+`
	// npmGlobalOption: npm options before the subcommand, each with an optional value.
	npmGlobalOption = `\s+-\S+(?:\s+(?!(?:install|i)(?:\s|$))[^\s-]\S*)?`
	// npmValueOption: options after the subcommand whose value is a separate word.
	npmValueOption = `\s+--(?:registry|omit|include|cache|prefix|userconfig|loglevel|install-strategy|workspace|tag|before)\s+[^\s-]\S*`
	// npmRedirection is an output or input redirection.
	npmRedirection = `\s+(?:&|\d*)[<>]{1,2}&?\s*[^\s<>]\S*`
	// dockerQuotedString runs to the end of the text when the string is never closed.
	dockerQuotedString = `'[^']*(?:'|$)|"(?:[^"\\]|\\(?:[\s\S]|$))*(?:"|$)`
)

var (
	bareNpmInstall = jsre.MustCompile(
		`^\s*(?:(?:if|elif|while|until|then|do|else)\s+)?(?:!\s+)?(?:`+npmAssignment+`)*(npm(?:`+npmGlobalOption+`)*\s+(?:install|i)(?:`+npmValueOption+`|`+npmRedirection+`|\s+-\S+)*)\s*$`, "")
	// ciCannotReplace: without a lockfile `npm ci` has nothing to install from.
	ciCannotReplace    = jsre.MustCompile(`(?:^|\s)(?:--no-package-lock|--package-lock=false|--package-lock-only)(?=\s|$)`, "")
	shellName          = jsre.MustCompile(`^(?:\/(?:usr\/)?bin\/)?(?:ba|da|a|z)?sh$`, "")
	shellScriptFlag    = jsre.MustCompile(`^-[A-Za-z]*c$`, "")
	shellScriptCommand = jsre.MustCompile(`^\s*(?:(?:if|elif|while|until|then|do|else)\s+)?(?:[\w./-]*\/)?(?:ba|da|a|z)?sh\s+-[A-Za-z]*c\s*$`, "")
	lockfileTest       = jsre.MustCompile(`(?:\[\[?|\btest)\s+-[ef]\s+(?:\S*\/)?package-lock\.json\b`, "")
	shellHeredocOnly   = jsre.MustCompile(`^\d*<<-?\S+$`, "")
	quotedOrCharacter  = jsre.MustCompile(dockerQuotedString+`|[\s\S]`, "g")
	shellPiece         = jsre.MustCompile(dockerQuotedString+`|[;&|()\n]|[\s\S]`, "g")
	commandSeparator   = jsre.MustCompile(`^[;&|()\n]$`, "")
	elseCommand        = jsre.MustCompile(`^\s*else\s`, "")
	quotedStart        = jsre.MustCompile(`^['"]`, "")
	escapedCharacter   = jsre.MustCompile(`\\([\s\S])`, "g")
)

// commandHeadLimit: only a short command head is checked for `sh -c`, so a long command with many quoted words stays
// linear.
const commandHeadLimit = 64

func baseNameOf(file string) string {
	return file[strings.LastIndex(file, "/")+1:]
}

func isInDevelopmentFolder(file string) bool {
	folders := strings.Split(file, "/")
	for _, folder := range folders[:len(folders)-1] {
		for _, word := range folderWordSeparator.Split(jskit.ToLowerCase(folder)) {
			if developmentFolderWords.Has(word) {
				return true
			}
		}
	}
	return false
}

func IsDockerfile(file string) bool {
	baseName := baseNameOf(file)
	return dockerfileName.Test(baseName) && !nonDockerfileExtension.Test(baseName)
}

// isPublicPemFile: a `.pem` named as a public key holds nothing secret, unless another part of its name still says
// private, key or secret.
func isPublicPemFile(baseName string) bool {
	if !strings.HasSuffix(jskit.ToLowerCase(baseName), ".pem") {
		return false
	}
	remainder := publicKeyNamePart.Replace(baseName, func(*jsre.Match) string { return "-" })
	return remainder != baseName && !privateNameWord.Test(remainder)
}

type dockerHeredocLine struct {
	line int
	text string
}

type dockerInstruction struct {
	line int
	name string
	args string
	// heredocLines holds the body lines of the RUN heredocs that follow the instruction; hasHeredocLines is false
	// where the TypeScript leaves the member undefined.
	heredocLines    []dockerHeredocLine
	hasHeredocLines bool
}

type dockerStage struct {
	image string
	// alias is nil when undefined.
	alias        *string
	line         int
	instructions []*dockerInstruction
}

type heredocDelimiter struct {
	name      string
	stripTabs bool
}

func heredocDelimiters(instruction *dockerInstruction) []heredocDelimiter {
	if !strings.Contains(instruction.args, "<<") {
		return []heredocDelimiter{}
	}
	command := instruction.name + " " + instruction.args
	if instruction.name == "ONBUILD" {
		command = instruction.args
	}
	if !heredocCommand.Test(command) {
		return []heredocDelimiter{}
	}
	delimiters := []heredocDelimiter{}
	// Inspect whole shell words: a quoted or escaped "<<EOF" argument is literal text.
	words := shellWord.All(command)
	for position := 0; position < len(words); position++ {
		word := words[position].Groups[0]
		// BuildKit also joins a bare << operator with the following delimiter word.
		token := word
		if bareHeredoc.Test(word) && position+1 < len(words) {
			position++
			token = word + words[position].Groups[0]
		}
		marker := heredocMarker.Exec(token)
		if marker == nil {
			continue
		}
		name := heredocName.Replace(marker.Groups[2], func(match *jsre.Match) string {
			if single, ok := match.Group(1); ok {
				return single
			}
			if double, ok := match.Group(2); ok {
				return heredocEscape.Replace(double, func(escaped *jsre.Match) string { return escaped.Groups[1] })
			}
			escaped, _ := match.Group(3)
			return escaped
		})
		delimiters = append(delimiters, heredocDelimiter{name: name, stripTabs: marker.Groups[1] == "-"})
	}
	return delimiters
}

type pendingInstruction struct {
	line int
	text strings.Builder
}

func logicalInstructions(text string) []*dockerInstruction {
	instructions := []*dockerInstruction{}
	var pending *pendingInstruction
	delimiters := []heredocDelimiter{}
	nextDelimiter := 0
	escape := "\\"
	readingDirectives := true
	finishPending := func() {
		if pending == nil {
			return
		}
		text := pending.text.String()
		if name := instructionWord.Exec(text); name != nil {
			word := name.Groups[0]
			instruction := &dockerInstruction{
				line: pending.line,
				name: jskit.ToUpperCase(word),
				args: jskit.TrimStart(text[len(word):]),
			}
			delimiters = heredocDelimiters(instruction)
			if len(delimiters) > 0 && instruction.name == "RUN" {
				instruction.heredocLines = []dockerHeredocLine{}
				instruction.hasHeredocLines = true
			}
			instructions = append(instructions, instruction)
			nextDelimiter = 0
		}
		pending = nil
	}
	for index, rawLine := range lineBreak.Split(text) {
		if nextDelimiter < len(delimiters) {
			delimiter := delimiters[nextDelimiter]
			candidate := rawLine
			if delimiter.stripTabs {
				candidate = leadingTabs.Replace(rawLine, func(*jsre.Match) string { return "" })
			}
			if candidate == delimiter.name {
				nextDelimiter++
			} else if len(instructions) > 0 && instructions[len(instructions)-1].hasHeredocLines {
				last := instructions[len(instructions)-1]
				last.heredocLines = append(last.heredocLines, dockerHeredocLine{line: index + 1, text: jskit.Trim(rawLine)})
			}
			continue
		}
		trimmed := jskit.Trim(rawLine)
		if readingDirectives {
			directive := directiveLine.Exec(trimmed)
			readingDirectives = directive != nil
			if directive != nil && jskit.ToLowerCase(directive.Groups[1]) == "escape" && (directive.Groups[2] == "\\" || directive.Groups[2] == "`") {
				escape = directive.Groups[2]
			}
		}
		// Docker skips empty and comment lines, also inside a continuation.
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			continue
		}
		continued := strings.HasSuffix(trimmed, escape) && !(len(trimmed) >= 2 && trimmed[len(trimmed)-2:len(trimmed)-1] == escape)
		content := trimmed
		if continued {
			content = trimmed[:len(trimmed)-1]
		}
		if pending != nil {
			pending.text.WriteByte(' ')
		} else {
			pending = &pendingInstruction{line: index + 1}
		}
		pending.text.WriteString(content)
		if !continued {
			finishPending()
		}
	}
	// A continuation on the last line still ends the instruction.
	finishPending()
	return instructions
}

// newStage is the stage a `FROM` instruction starts.
func newStage(instruction *dockerInstruction) *dockerStage {
	tokens := []string{}
	for _, token := range dockerWhitespace.Split(instruction.args) {
		if !strings.HasPrefix(token, "--") {
			tokens = append(tokens, token)
		}
	}
	aliasIndex := -1
	for position, token := range tokens {
		if jskit.ToLowerCase(token) == "as" {
			aliasIndex = position
			break
		}
	}
	var alias *string
	if aliasIndex != -1 && aliasIndex+1 < len(tokens) {
		lowered := jskit.ToLowerCase(tokens[aliasIndex+1])
		alias = &lowered
	}
	image := ""
	if len(tokens) > 0 {
		image = tokens[0]
	}
	return &dockerStage{image: image, alias: alias, line: instruction.line, instructions: []*dockerInstruction{}}
}

func parseStages(instructions []*dockerInstruction) []*dockerStage {
	stages := []*dockerStage{}
	for _, instruction := range instructions {
		if instruction.name == "FROM" {
			stages = append(stages, newStage(instruction))
		} else if len(stages) > 0 {
			last := stages[len(stages)-1]
			last.instructions = append(last.instructions, instruction)
		}
	}
	return stages
}

// stagesByAlias is the first stage of each alias, which `stages.find((stage) => stage.alias === name)` returns. A file
// can hold thousands of stages, and each one looks up its base.
func stagesByAlias(stages []*dockerStage) map[string]*dockerStage {
	byAlias := map[string]*dockerStage{}
	for _, stage := range stages {
		if stage.alias == nil {
			continue
		}
		if _, known := byAlias[*stage.alias]; !known {
			byAlias[*stage.alias] = stage
		}
	}
	return byAlias
}

func stageBase(stage *dockerStage, byAlias map[string]*dockerStage) *dockerStage {
	return byAlias[jskit.ToLowerCase(stage.image)]
}

func unpinnedFinding(stage *dockerStage, buildsOnEarlierStage bool) *rule.Finding {
	image := stage.image
	if image == "" || image == "scratch" || strings.Contains(image, "$") || strings.Contains(image, "@") {
		return nil
	}
	if buildsOnEarlierStage {
		return nil
	}
	tag := ""
	if parts := strings.Split(baseNameOf(image), ":"); len(parts) > 1 {
		tag = parts[1]
	}
	if tag != "" && tag != "latest" {
		return nil
	}
	problem := "has no tag"
	if tag != "" {
		problem = "uses the :latest tag"
	}
	finding := rule.EmptyFinding().Set("ruleId", "dockerfile-unpinned-base-image").Set("line", stage.line).
		Set("message", `Base image "`+image+`" `+problem+". Pin a version tag, or a digest for reproducible builds.")
	// A workspace image for an editor is meant to track its vendor's latest.
	if !gitpodWorkspaceImage.Test(image) {
		confirm(finding, evidence.UnversionedBaseImage)
	}
	return finding
}

// effectiveUser: the last USER wins; a stage without one inherits from its base stage.
func effectiveUser(stage *dockerStage, byAlias map[string]*dockerStage, visited map[*dockerStage]bool) *dockerInstruction {
	var users []*dockerInstruction
	for _, instruction := range stage.instructions {
		if instruction.name == "USER" {
			users = append(users, instruction)
		}
	}
	if len(users) > 0 {
		return users[len(users)-1]
	}
	base := stageBase(stage, byAlias)
	if base == nil || visited[base] {
		return nil
	}
	visited[stage] = true
	return effectiveUser(base, byAlias, visited)
}

// registryImage is the registry image a stage ultimately builds on, following FROM <earlier stage> links.
func registryImage(stage *dockerStage, byAlias map[string]*dockerStage, visited map[*dockerStage]bool) string {
	base := stageBase(stage, byAlias)
	if base == nil || visited[base] {
		return stage.image
	}
	visited[stage] = true
	return registryImage(base, byAlias, visited)
}

func userName(user *dockerInstruction) string {
	return strings.Split(jskit.Trim(user.args), ":")[0]
}

// dynamicBaseRunsAsNonRoot: every stage the dynamic name can select ends as a non-root user.
func dynamicBaseRunsAsNonRoot(final *dockerStage, stages []*dockerStage, byAlias map[string]*dockerStage, instructions []*dockerInstruction) bool {
	argumentInstructions := make([]filesci.ArgumentInstruction, 0, len(instructions))
	for _, instruction := range instructions {
		argumentInstructions = append(argumentInstructions, filesci.ArgumentInstruction{Line: instruction.line, Name: instruction.name, Args: instruction.args})
	}
	defaults := filesci.ArgumentDefaults(argumentInstructions, final.line)
	candidates := filesci.CandidateBaseStages(final.image, stages[:len(stages)-1], defaults, func(stage *dockerStage) *string { return stage.alias })
	if len(candidates) == 0 {
		return false
	}
	for _, candidate := range candidates {
		user := effectiveUser(candidate, byAlias, map[*dockerStage]bool{})
		if user == nil {
			return false
		}
		name := userName(user)
		if strings.Contains(name, "$") || rootUserName.Test(name) {
			return false
		}
	}
	return true
}

func inheritedRootReason(image string) string {
	imageName := strings.Split(baseNameOf(image), ":")[0]
	if privilegeDroppingImage.Test(imageName) {
		return privilegeDroppingReason
	}
	if gitpodWorkspaceImage.Test(image) {
		return gitpodReason
	}
	return ""
}

// stageChain is the stage followed by the earlier stages it builds on.
func stageChain(stage *dockerStage, byAlias map[string]*dockerStage) []*dockerStage {
	chain := []*dockerStage{}
	seen := map[*dockerStage]bool{}
	for ; stage != nil && !seen[stage]; stage = stageBase(stage, byAlias) {
		seen[stage] = true
		chain = append(chain, stage)
	}
	return chain
}

func isDevelopmentStage(chain []*dockerStage) bool {
	return slices.ContainsFunc(chain, func(stage *dockerStage) bool {
		return stage.alias != nil && developmentName.Test(*stage.alias)
	})
}

// servesAsRoot: the final image starts a server, on an image known to run it as root, and nothing on the way hands it
// to another account or marks the image as a development one. A port tells a server from a command-line tool.
func servesAsRoot(final *dockerStage, byAlias map[string]*dockerStage) bool {
	image := registryImage(final, byAlias, map[*dockerStage]bool{})
	if !rootByDefaultImage.Test(image) {
		return false
	}
	chain := stageChain(final, byAlias)
	if isDevelopmentStage(chain) {
		return false
	}
	// The last CMD and ENTRYPOINT win, and both can take part in the start.
	startedBy := map[string]bool{}
	exposesPort := false
	for _, stage := range chain {
		for position := len(stage.instructions) - 1; position >= 0; position-- {
			instruction := stage.instructions[position]
			if accountSwitch.Test(instruction.args) || (instruction.name == "ENV" && developmentMode.Test(instruction.args)) {
				return false
			}
			switch instruction.name {
			case "EXPOSE":
				exposesPort = true
			case "CMD", "ENTRYPOINT":
				if startedBy[instruction.name] {
					continue
				}
				startedBy[instruction.name] = true
				if unreadStart.Test(instruction.args) || developmentCommand.Test(instruction.args) {
					return false
				}
			}
		}
	}
	if len(startedBy) == 0 {
		return selfStartingImage.Test(image)
	}
	return exposesPort
}

// confirm attaches the evidence that shows a finding of a rule hidden by default.
func confirm(finding *rule.Finding, reason string) {
	finding.Set("confidence", "confirmed").Set("confidenceReason", reason)
}

func rootFinding(stages []*dockerStage, byAlias map[string]*dockerStage, instructions []*dockerInstruction) *rule.Finding {
	final := stages[len(stages)-1]
	user := effectiveUser(final, byAlias, map[*dockerStage]bool{})
	if user == nil {
		image := registryImage(final, byAlias, map[*dockerStage]bool{})
		if image == "scratch" || nonRootImage.Test(image) {
			return nil
		}
		if dynamicBaseRunsAsNonRoot(final, stages, byAlias, instructions) {
			return nil
		}
		contextualReason := inheritedRootReason(image)
		finding := rule.EmptyFinding().Set("ruleId", "dockerfile-runs-as-root").Set("line", final.line).
			SetIf(contextualReason != "", "contextualReason", contextualReason).
			Set("message", "The final stage inherits its user from the base image. Verify the inherited user is non-root or set USER explicitly.")
		if contextualReason == "" && servesAsRoot(final, byAlias) {
			confirm(finding, evidence.RootByDefaultImage)
		}
		return finding
	}
	name := userName(user)
	if strings.Contains(name, "$") || !rootUserName.Test(name) {
		return nil
	}
	hasEntrypoint := false
	hasDropTool := false
	for _, instruction := range final.instructions {
		if instruction.name == "ENTRYPOINT" {
			hasEntrypoint = true
		}
		if instruction.name == "RUN" && privilegeDropTool.Test(instruction.args) {
			hasDropTool = true
		}
	}
	dropsPrivileges := hasEntrypoint && hasDropTool
	return rule.EmptyFinding().Set("ruleId", "dockerfile-runs-as-root").Set("line", user.line).
		SetIf(dropsPrivileges, "contextualReason", privilegeDropReason).
		Set("message", "The final USER is root, so the container runs as root. Switch to a non-root account.")
}

type dockerPair struct {
	key   string
	value string
}

func assignments(args string) []dockerPair {
	pairs := []dockerPair{}
	for _, match := range dockerKeyValue.All(args) {
		pairs = append(pairs, dockerPair{
			key: match.Groups[1],
			value: quotedAssignment.Replace(match.Groups[2], func(quoted *jsre.Match) string {
				return quoted.Groups[2]
			}),
		})
	}
	return pairs
}

// envAssignments: ENV also accepts the legacy `ENV KEY value` form.
func envAssignments(args string) []dockerPair {
	if legacyEnvAssignment.Test(args) {
		return assignments(args)
	}
	parts := dockerWhitespace.Split(args)
	if parts[0] != "" && len(parts) > 1 {
		return []dockerPair{{key: parts[0], value: strings.Join(parts[1:], " ")}}
	}
	return []dockerPair{}
}

// jsonStringArray is `JSON.parse(text)` as an array of strings; ok is false for a SyntaxError, a value that is not an
// array and an array with a non-string member.
func jsonStringArray(text string) (words []string, ok bool) {
	parsed, err := jskit.JSONParse(text)
	if err != nil {
		return nil, false
	}
	items, isArray := parsed.([]any)
	if !isArray {
		return nil, false
	}
	words = make([]string, 0, len(items))
	for _, item := range items {
		word, isString := item.(string)
		if !isString {
			return nil, false
		}
		words = append(words, word)
	}
	return words, true
}

func copySources(args string) []string {
	if fromOperand.Test(args) {
		return []string{}
	}
	operands := leadingFlags.Replace(args, func(*jsre.Match) string { return "" })
	if strings.HasPrefix(operands, "[") {
		paths, ok := jsonStringArray(operands)
		if !ok || len(paths) == 0 {
			return []string{}
		}
		return paths[:len(paths)-1]
	}
	words := []string{}
	for _, word := range dockerWhitespace.Split(operands) {
		if word != "" && !strings.HasPrefix(word, "--") {
			words = append(words, word)
		}
	}
	if len(words) == 0 {
		return words
	}
	return words[:len(words)-1]
}

func secretBuildFindings(instruction *dockerInstruction, isolatedBuildStage bool, shippedStage bool) []*rule.Finding {
	name, args, line := instruction.name, instruction.args, instruction.line
	findings := []*rule.Finding{}
	if name == "ARG" || name == "ENV" {
		var pairs []dockerPair
		if name == "ARG" {
			pairs = assignments(args)
		} else {
			pairs = envAssignments(args)
		}
		for _, pair := range pairs {
			if !filesci.IsSecretKey(pair.key) || filesci.IsPlaceholderValue(pair.value, pair.key) {
				continue
			}
			finding := rule.EmptyFinding().Set("ruleId", "dockerfile-secret-in-build").Set("line", line)
			finding.SetIf(isolatedBuildStage && name == "ARG" && debugSentinel.Test(pair.value), "contextualReason", debugSentinelReason)
			finding.Set("message", name+` "`+pair.key+`" has a secret default baked into the image layers. Pass it at run time or as a build secret mount.`)
			findings = append(findings, finding)
		}
		return findings
	}
	if name != "COPY" && name != "ADD" {
		return findings
	}
	for _, source := range copySources(args) {
		baseName := baseNameOf(source)
		if secretFile.Test(baseName) && !templateEnvFile.Test(baseName) && !isPublicPemFile(baseName) {
			finding := rule.EmptyFinding().Set("ruleId", "dockerfile-secret-in-build").Set("line", line).
				Set("message", name+` puts "`+baseName+`" into the image. Mount it as a build secret or provide it at run time.`)
			if shippedStage && runtimeSecretFile.Test(baseName) {
				confirm(finding, evidence.ShippedSecretFile)
			}
			findings = append(findings, finding)
		}
	}
	return findings
}

func remoteAddFindings(instruction *dockerInstruction) []*rule.Finding {
	if instruction.name != "ADD" || checksumFlag.Test(instruction.args) {
		return nil
	}
	hasRemote := false
	for _, word := range copySources(instruction.args) {
		if remoteUrl.Test(word) {
			hasRemote = true
			break
		}
	}
	if !hasRemote {
		return nil
	}
	return []*rule.Finding{rule.EmptyFinding().Set("ruleId", "dockerfile-add-remote-url").Set("line", instruction.line).
		Set("message", "ADD fetches a remote URL without verification. Download with curl and check a checksum, or COPY a local file.")}
}

// withoutShellComment is the command up to a `#` that starts a word outside quotes.
func withoutShellComment(command string) string {
	var previous rune
	hasPrevious := false
	for _, match := range quotedOrCharacter.All(command) {
		part := match.Groups[0]
		if part == "#" && (!hasPrevious || jskit.IsWhitespace(previous)) {
			return jskit.TrimEnd(command[:match.Index])
		}
		if part != "" {
			previous, _ = utf8.DecodeLastRuneInString(part)
			hasPrevious = true
		}
	}
	return command
}

// unquoted is the text of a quoted word without its quotes and escapes.
func unquoted(word string) string {
	closed := len(word) > 1 && strings.HasSuffix(word, word[:1])
	end := len(word)
	if closed {
		end--
	}
	body := jenkinsSlice(word, 1, end)
	if strings.HasPrefix(word, `"`) {
		return escapedCharacter.Replace(body, func(match *jsre.Match) string { return match.Groups[1] })
	}
	return body
}

// isShellScriptCommand: the command so far is `sh -c`, whose next quoted word is a script. A UTF-16 unit takes up to
// three bytes, so a longer head cannot be within the limit and needs no copy.
func isShellScriptCommand(command []byte) bool {
	const maximumUnitBytes = 3
	if len(command) > commandHeadLimit*maximumUnitBytes {
		return false
	}
	head := string(command)
	return tsx.UTF16Len(head) <= commandHeadLimit && shellScriptCommand.Test(head)
}

// simpleCommands are the simple commands of a shell line, split at unquoted `;`, `&`, `|`, `(`, `)` and newlines.
// Quoted text becomes the placeholder word `_`, so `echo "cd app && npm install"` stays one echo, except the script of
// `sh -c "..."`, which that shell runs and is split the same way.
func simpleCommands(line string, nested bool) []string {
	commands := []string{}
	current := []byte{}
	for _, match := range shellPiece.All(line) {
		piece := match.Groups[0]
		// `2>&1` and `&> file` are redirections, not a background `&`.
		inRedirection := piece == "&" &&
			((len(current) > 0 && (current[len(current)-1] == '<' || current[len(current)-1] == '>')) ||
				(match.Index+1 < len(line) && line[match.Index+1] == '>'))
		if commandSeparator.Test(piece) && !inRedirection {
			commands = append(commands, string(current))
			current = current[:0]
		} else if !quotedStart.Test(piece) {
			current = append(current, piece...)
		} else if !nested && isShellScriptCommand(current) {
			commands = append(commands, simpleCommands(unquoted(piece), true)...)
			current = current[:0]
		} else {
			current = append(current, '_')
		}
	}
	return append(commands, string(current))
}

const (
	npmInstallNone     = ""
	npmInstallNormal   = "normal"
	npmInstallFallback = "fallback"
)

// npmInstallKind tells whether an install on this line is one `npm ci` could replace: normal, fallback when it only
// runs after a failed lockfile test, or none.
func npmInstallKind(line string) string {
	kind := npmInstallNone
	for _, command := range simpleCommands(line, false) {
		match := bareNpmInstall.Exec(command)
		if match == nil {
			continue
		}
		npmCommand, _ := match.Group(1)
		if ciCannotReplace.Test(npmCommand) {
			continue
		}
		if !elseCommand.Test(command) || !lockfileTest.Test(line) {
			return npmInstallNormal
		}
		kind = npmInstallFallback
	}
	return kind
}

// runCommand is the RUN command without its flags or a trailing shell comment, with an exec-form array
// (`["npm", "install"]`) joined into words.
func runCommand(args string) string {
	command := leadingFlags.Replace(args, func(*jsre.Match) string { return "" })
	if !strings.HasPrefix(command, "[") {
		return withoutShellComment(command)
	}
	words, ok := jsonStringArray(command)
	if !ok {
		return command
	}
	// A shell's `-c` script, with any later words as its positional arguments.
	if len(words) >= 3 && shellName.Test(words[0]) && shellScriptFlag.Test(words[1]) {
		return words[2]
	}
	return strings.Join(words, " ")
}

type runLine struct {
	line    int
	command string
}

type pendingRunLine struct {
	line    int
	command strings.Builder
}

// runCommands are the shell commands a RUN executes, each with the line it is on.
func runCommands(instruction *dockerInstruction) []runLine {
	command := runCommand(instruction.args)
	if !instruction.hasHeredocLines || !shellHeredocOnly.Test(command) {
		return []runLine{{line: instruction.line, command: command}}
	}
	// A body line ending in a backslash continues on the next one, as in the shell.
	commands := []runLine{}
	var pending *pendingRunLine
	for _, body := range instruction.heredocLines {
		continued := strings.HasSuffix(body.text, "\\")
		part := body.text
		if continued {
			part = body.text[:len(body.text)-1]
		}
		if pending != nil {
			pending.command.WriteByte(' ')
		} else {
			pending = &pendingRunLine{line: body.line}
		}
		pending.command.WriteString(part)
		if continued {
			continue
		}
		commands = append(commands, runLine{line: pending.line, command: withoutShellComment(pending.command.String())})
		pending = nil
	}
	if pending != nil {
		commands = append(commands, runLine{line: pending.line, command: withoutShellComment(pending.command.String())})
	}
	return commands
}

// lockfileFolderLimit bounds what each stage copies from its base, so a file with thousands of stages stays linear.
const lockfileFolderLimit = 64

// npmFolders follows the folders a stage puts a package lockfile in. Folders with a variable are compared as written.
type npmFolders struct {
	workingFolder string
	withLockfile  map[string]bool
}

// copied is the state a stage starts with: that of the stage it builds on.
func (folders *npmFolders) copied() *npmFolders {
	started := &npmFolders{workingFolder: "/", withLockfile: map[string]bool{}}
	if folders != nil {
		started.workingFolder = folders.workingFolder
		maps.Copy(started.withLockfile, folders.withLockfile)
	}
	return started
}

func resolveFolder(from string, folder string) string {
	folder = bracedVariable.Replace(strings.Trim(folder, `"'`), func(match *jsre.Match) string { return "$" + match.Groups[1] })
	if strings.HasPrefix(folder, "/") || strings.HasPrefix(folder, "$") {
		return path.Clean(folder)
	}
	return path.Join(from, folder)
}

// follow records a WORKDIR, a copied lockfile or a removed one.
func (folders *npmFolders) follow(instruction *dockerInstruction, lockfileBeside bool) {
	switch instruction.name {
	case "WORKDIR":
		folders.workingFolder = resolveFolder(folders.workingFolder, jskit.Trim(instruction.args))
	case "COPY", "ADD":
		if lockfileSource.Test(instruction.args) || (lockfileBeside && lockfileGlobBeside.Test(instruction.args)) {
			words := dockerWhitespace.Split(jskit.Trim(strings.Trim(jskit.Trim(instruction.args), "[]")))
			destination := resolveFolder(folders.workingFolder, words[len(words)-1])
			if lockfileName.Test(path.Base(destination)) {
				destination = path.Dir(destination)
			}
			if len(folders.withLockfile) < lockfileFolderLimit {
				folders.withLockfile[destination] = true
			}
		}
	case "RUN":
		if lockfileRemoval.Test(instruction.args) || slices.ContainsFunc(instruction.heredocLines, func(line dockerHeredocLine) bool { return lockfileRemoval.Test(line.text) }) {
			clear(folders.withLockfile)
		} else if mount := lockfileMount.Exec(instruction.args); mount != nil && len(folders.withLockfile) < lockfileFolderLimit {
			folders.withLockfile[path.Dir(resolveFolder(folders.workingFolder, mount.Groups[1]))] = true
		}
	}
}

// installsOverLockfile tells whether an npm install on this line runs in a folder that has the lockfile, and the
// folder the shell is in afterwards.
func (folders *npmFolders) installsOverLockfile(line string, shellFolder string) (found bool, folder string) {
	for _, command := range simpleCommands(line, false) {
		if change := folderChange.Exec(command); change != nil {
			shellFolder = resolveFolder(shellFolder, change.Groups[1])
			continue
		}
		if npmInstallKind(command) != npmInstallNormal {
			continue
		}
		installFolder := shellFolder
		if prefix := npmPrefix.Exec(command); prefix != nil {
			installFolder = resolveFolder(shellFolder, prefix.Groups[1])
		}
		found = found || folders.withLockfile[installFolder]
	}
	return found, shellFolder
}

// npmInstallFindings: `inherited` is true when the stage builds FROM an earlier stage that already has the lockfile.
func npmInstallFindings(stage *dockerStage, lockfileBeside bool, inherited bool, folders *npmFolders) (findings []*rule.Finding, hasLockfile bool) {
	copiesLockfile := func(args string) bool {
		return lockfileSource.Test(args) || (lockfileBeside && lockfileGlob.Test(args))
	}
	lockfileCopied := inherited
	findings = []*rule.Finding{}
	for _, instruction := range stage.instructions {
		name, args := instruction.name, instruction.args
		folders.follow(instruction, lockfileBeside)
		if (name == "COPY" || name == "ADD") && copiesLockfile(args) {
			lockfileCopied = true
		}
		if name != "RUN" || (!lockfileCopied && !copiesLockfile(args)) {
			continue
		}
		shellFolder := folders.workingFolder
		for _, run := range runCommands(instruction) {
			var overLockfile bool
			overLockfile, shellFolder = folders.installsOverLockfile(run.command, shellFolder)
			// One finding per command line when any install on it is one `npm ci` could replace.
			kind := npmInstallKind(run.command)
			if kind == npmInstallNone {
				continue
			}
			finding := rule.EmptyFinding().Set("ruleId", "dockerfile-npm-install").Set("line", run.line).
				Set("message", "RUN uses `npm install` although the stage has the lockfile. When package.json and the lockfile disagree, npm install resolves other versions and rewrites the lockfile instead of failing, and it is slower than `npm ci`. Use `npm ci`.")
			if kind == npmInstallFallback {
				finding.Set("contextualReason", lockfileFallbackReason)
			} else if overLockfile {
				confirm(finding, evidence.UnlockedInstall)
			}
			findings = append(findings, finding)
		}
	}
	return findings, lockfileCopied
}

// HasLockfileBeside reads the file system. Only package-lock.json counts, because the `package*.json` glob does not
// copy npm-shrinkwrap.json.
func HasLockfileBeside(fileSystem vfs.FS, file string) bool {
	lockfile := file[:strings.LastIndexAny(file, `/\`)+1] + "package-lock.json"
	return fileSystem.FileExists(lockfile) || fileSystem.DirectoryExists(lockfile)
}

// startsAsDockerfile: comments, blank lines and parser directives are already skipped, so this is the first
// instruction.
func startsAsDockerfile(instructions []*dockerInstruction) bool {
	if len(instructions) == 0 {
		return false
	}
	first := instructions[0]
	if first.name == "ARG" {
		return true
	}
	return first.name == "FROM" && !pythonImport.Test(first.args)
}

const filesIndexUnit = "R-sec-files-index"

func init() {
	rule.RegisterDirect(rule.Direct{
		Entry: "checkDockerfile", Checker: "sec", Unit: filesIndexUnit, Run: replayCheckDockerfile,
		Rules: []string{"dockerfile-add-remote-url", "dockerfile-npm-install", "dockerfile-runs-as-root", "dockerfile-secret-in-build", "dockerfile-unpinned-base-image"},
	})
}

// DirectTargetText is the text of the file a direct-call golden passed to the function.
func DirectTargetText(call *rule.DirectCall) (string, error) {
	text, found := call.Files[call.Target]
	if !found {
		return "", rule.Unsupported("the golden of %s records no text for its target %q", call.Entry, call.Target)
	}
	return text, nil
}

// directArgument decodes the recorded argument key into target; found is false when the test passed none (or null).
func directArgument(call *rule.DirectCall, key string, target any) (found bool, err error) {
	raw, recorded := call.Arguments[key]
	if !recorded || string(raw) == "null" {
		return false, nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return false, rule.Unsupported("the %s argument of %s is not readable: %v", key, call.Entry, err)
	}
	return true, nil
}

// directFileArgument is the file name the test passed, as the golden's fileArgument records it.
func directFileArgument(call *rule.DirectCall) (string, error) {
	var file string
	found, err := directArgument(call, "fileArgument", &file)
	if err != nil {
		return "", err
	}
	if !found {
		return "", rule.Unsupported("the golden of %s records no fileArgument", call.Entry)
	}
	return file, nil
}

func replayCheckDockerfile(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := DirectTargetText(call)
	if err != nil {
		return nil, err
	}
	file, err := directFileArgument(call)
	if err != nil {
		return nil, err
	}
	var beside bool
	found, err := directArgument(call, "lockfileBeside", &beside)
	if err != nil {
		return nil, err
	}
	if !found {
		// The default reads the disk relative to the test's working directory, as existsSync does.
		beside = HasLockfileBeside(call.Scan.FS, tspath.ResolvePath(call.Scan.CurrentDirectory, file))
	}
	return CheckDockerfile(call.Scan.FS, file, text, &beside), nil
}

// CheckDockerfile takes a nil lockfileBeside to mean HasLockfileBeside(fileSystem, file) (hence the file system
// parameter).
func CheckDockerfile(fileSystem vfs.FS, file string, text string, lockfileBeside *bool) []model.FileFinding {
	var beside bool
	if lockfileBeside != nil {
		beside = *lockfileBeside
	} else {
		beside = HasLockfileBeside(fileSystem, file)
	}
	instructions := logicalInstructions(text)
	if languageExtension.Test(baseNameOf(file)) && !startsAsDockerfile(instructions) {
		return []model.FileFinding{}
	}
	stages := parseStages(instructions)
	if len(stages) == 0 {
		return []model.FileFinding{}
	}
	byAlias := stagesByAlias(stages)
	findings := []*rule.Finding{rootFinding(stages, byAlias, instructions)}
	earlierAliases := map[string]bool{}
	for _, stage := range stages {
		findings = append(findings, unpinnedFinding(stage, earlierAliases[jskit.ToLowerCase(stage.image)]))
		if stage.alias != nil {
			earlierAliases[*stage.alias] = true
		}
	}
	stagesWithLockfile := map[string]bool{}
	npmFoldersByStage := map[string]*npmFolders{}
	for _, stage := range stages {
		inherited := stagesWithLockfile[jskit.ToLowerCase(stage.image)]
		folders := npmFoldersByStage[jskit.ToLowerCase(stage.image)].copied()
		install, hasLockfile := npmInstallFindings(stage, beside, inherited, folders)
		findings = append(findings, install...)
		if stage.alias != nil {
			npmFoldersByStage[*stage.alias] = folders
		}
		if hasLockfile && stage.alias != nil && *stage.alias != "" {
			stagesWithLockfile[*stage.alias] = true
		}
	}
	baseImages := map[string]bool{}
	dynamicBase := false
	for _, stage := range stages {
		baseImages[jskit.ToLowerCase(stage.image)] = true
		if strings.Contains(stage.image, "$") {
			dynamicBase = true
		}
	}
	isolatedArguments := map[*dockerInstruction]bool{}
	for _, stage := range stages[:len(stages)-1] {
		if dynamicBase || stage.alias == nil || *stage.alias == "" || baseImages[*stage.alias] {
			continue
		}
		for _, instruction := range stage.instructions {
			if instruction.name == "ARG" {
				isolatedArguments[instruction] = true
			}
		}
	}
	shippedInstructions := map[*dockerInstruction]bool{}
	if shippedStages := stageChain(stages[len(stages)-1], byAlias); !isDevelopmentStage(shippedStages) {
		for _, stage := range shippedStages {
			for _, instruction := range stage.instructions {
				shippedInstructions[instruction] = true
			}
		}
	}
	for _, instruction := range instructions {
		findings = append(findings, secretBuildFindings(instruction, isolatedArguments[instruction], shippedInstructions[instruction])...)
		findings = append(findings, remoteAddFindings(instruction)...)
	}
	isDevelopmentFile := developmentName.Test(baseNameOf(file)) || isInDevelopmentFolder(file)
	result := []model.FileFinding{}
	for _, finding := range findings {
		if finding == nil {
			continue
		}
		withColumn := rule.EmptyFinding().Set("column", 1)
		withColumn.Assign(&finding.Object)
		withColumn.SetIf(isDevelopmentFile, "contextualReason", developmentReason)
		result = append(result, withColumn)
	}
	return result
}
