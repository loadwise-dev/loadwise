package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

var (
	runfileTask       = jsre.MustCompile(`^\[[\w-]+\]$`, "")
	denoRun           = jsre.MustCompile(`^(['"])deno +run +(?:(?:--allow-all|-A) +)?([\w./-]+)\1$`, "")
	jobsBlock         = jsre.MustCompile(`^jobs:\s*(?:#.*)?$`, "")
	stepsBlock        = jsre.MustCompile(`^steps:\s*(?:#.*)?$`, "")
	jobBlock          = jsre.MustCompile(`^[\w-]+:\s*(?:#.*)?$`, "")
	runKey            = jsre.MustCompile(`^run:\s+(\S.*)$`, "")
	literalBlock      = jsre.MustCompile(`^\|[+-]?\s*(?:#.*)?$`, "")
	workflowDefaults  = jsre.MustCompile(`^(?:['"]?defaults['"]?|<<)\s*:`, "")
	stepOverrides     = jsre.MustCompile(`^(?:['"]?(?:working-directory|shell|uses)['"]?|<<)\s*:`, "")
	nodeCommand       = jsre.MustCompile(`^node +([\w./='"@:-]+(?: +[\w./='"@:-]+)*)(?: +&)?(?: +#.*)?$`, "")
	spaceRun          = jsre.MustCompile(` +`, "")
	quotedTarget      = jsre.MustCompile(`^(['"])(.*)\1$`, "")
	sourceExtension   = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "")
	workflowLine      = jsre.MustCompile(`^( *)([^ \t#].*)$`, "")
	workflowLineBreak = jsre.MustCompile(`\r?\n`, "")
	preloadFlags      = map[string]bool{"-r": true, "--require": true, "--import": true, "--loader": true, "--experimental-loader": true, "--env-file": true}
	runtimeFlags      = map[string]bool{
		"--experimental-strip-types": true, "--experimental-transform-types": true, "--no-warnings": true,
		"--enable-source-maps": true, "--trace-warnings": true, "--test": true,
	}
)

// Recognize only simple runfile tasks. Other settings may change the working
// directory, and triple-quoted examples can contain apparent task headers.
func runfileDenoEntries(text string) []string {
	var paths []string
	var script, multiline string
	task := false
	finishTask := func() {
		if task && script != "" && sourcePath.Test(script) && !containsSegment(script, "..") {
			paths = append(paths, script)
		}
	}
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if multiline != "" {
			if strings.Contains(line, multiline) {
				multiline = ""
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			finishTask()
			task, script = runfileTask.Test(line), ""
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
			if !strings.Contains(value[3:], value[:3]) {
				multiline = value[:3]
			}
			task = false
			continue
		}
		switch strings.TrimSpace(key) {
		case "alias", "description":
		case "cmd":
			match := denoRun.Exec(value)
			if match == nil || script != "" {
				task = false
				continue
			}
			script, _ = match.Group(2)
		default:
			task = false
		}
	}
	finishTask()
	return paths
}

type workflowLineEntry struct {
	indentation int
	text        string
}

type workflowBlock struct {
	indentation int
	header      string
	children    []workflowLineEntry
}

// Only the workflow's block structure is needed. A block is one header followed by its indented
// children.
func directBlocks(lines []workflowLineEntry) []workflowBlock {
	blocks := []workflowBlock{}
	if len(lines) == 0 {
		return blocks
	}
	indentation := lines[0].indentation
	for _, line := range lines {
		indentation = min(indentation, line.indentation)
	}
	for start := 0; start < len(lines); {
		end := start + 1
		for end < len(lines) && lines[end].indentation > indentation {
			end++
		}
		blocks = append(blocks, workflowBlock{indentation: indentation, header: lines[start].text, children: lines[start+1 : end]})
		start = end
	}
	return blocks
}

// nodeScript returns ok=false for undefined.
func nodeScript(command string) (string, bool) {
	match := nodeCommand.Exec(command)
	if match == nil {
		return "", false
	}
	captured, _ := match.Group(1)
	args := spaceRun.Split(captured)
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "--" {
			if index+1 < len(args) {
				return args[index+1], true
			}
			return "", false
		}
		if runtimeFlags[token] {
			continue
		}
		if preloadFlags[token] {
			index++
			continue
		}
		if strings.Contains(token, "=") && preloadFlags[strings.Split(token, "=")[0]] {
			continue
		}
		// In particular, -e and -p run expressions. A later filename is just an argument.
		if strings.HasPrefix(token, "-") {
			return "", false
		}
		return token, true
	}
	return "", false
}

// literalNodePath returns ok=false for undefined.
func literalNodePath(step workflowBlock) (string, bool) {
	firstField := workflowLineEntry{indentation: step.indentation + 2, text: step.header[2:]}
	fields := directBlocks(append([]workflowLineEntry{firstField}, step.children...))
	for _, field := range fields {
		if stepOverrides.Test(field.header) {
			return "", false
		}
	}
	runs := []workflowBlock{}
	for _, field := range fields {
		if runKey.Test(field.header) {
			runs = append(runs, field)
		}
	}
	if len(runs) == 0 || len(runs) > 1 {
		return "", false
	}
	run := runs[0]
	runMatch := runKey.Exec(run.header)
	if runMatch == nil {
		return "", false
	}
	value, _ := runMatch.Group(1)
	// Ignore compound shell scripts, folded YAML and expressions rather than guessing which file
	// runs.
	command, hasCommand := "", false
	if literalBlock.Test(value) && len(run.children) == 1 {
		command, hasCommand = run.children[0].text, true
	}
	if command == "" && len(run.children) > 0 {
		return "", false
	}
	commandText := value
	if hasCommand {
		commandText = command
	}
	script, found := nodeScript(commandText)
	if !found {
		return "", false
	}
	target := script
	if quoted := quotedTarget.Exec(script); quoted != nil {
		target, _ = quoted.Group(2)
	}
	if target == "" || strings.HasPrefix(target, "-") || !sourceExtension.Test(target) {
		return "", false
	}
	relative := nodepath.Posix.Normalize(target)
	if !nodepath.Posix.IsAbsolute(relative) && !strings.HasPrefix(relative, "../") {
		return relative, true
	}
	return "", false
}

func workflowNodeEntries(text string) []string {
	entries := []string{}
	if text == "" {
		return entries
	}
	lines := []workflowLineEntry{}
	for _, line := range workflowLineBreak.Split(text) {
		if matched := workflowLine.Exec(line); matched != nil {
			indentation, _ := matched.Group(1)
			content, _ := matched.Group(2)
			lines = append(lines, workflowLineEntry{indentation: len(indentation), text: jskit.TrimEnd(content)})
		}
	}
	workflow := directBlocks(lines)
	for _, block := range workflow {
		if workflowDefaults.Test(block.header) {
			return entries
		}
	}
	var jobs *workflowBlock
	for index := range workflow {
		if jobsBlock.Test(workflow[index].header) {
			jobs = &workflow[index]
			break
		}
	}
	if jobs == nil {
		return entries
	}
	for _, job := range directBlocks(jobs.children) {
		if !jobBlock.Test(job.header) {
			continue
		}
		settings := directBlocks(job.children)
		hasDefaults := false
		for _, setting := range settings {
			if workflowDefaults.Test(setting.header) {
				hasDefaults = true
				break
			}
		}
		if hasDefaults {
			continue
		}
		var steps *workflowBlock
		for index := range settings {
			if stepsBlock.Test(settings[index].header) {
				steps = &settings[index]
				break
			}
		}
		if steps == nil {
			continue
		}
		for _, step := range directBlocks(steps.children) {
			if !strings.HasPrefix(step.header, "- ") {
				continue
			}
			if entry, found := literalNodePath(step); found {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}
