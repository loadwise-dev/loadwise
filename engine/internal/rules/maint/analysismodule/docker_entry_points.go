// Port of lib/maintainability/entry-points/docker-entry-points.ts.
package analysismodule

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

var (
	literalPath        = jsre.MustCompile(`^[\w./-]+$`, "")
	sourceScript       = jsre.MustCompile(`\.[cm]?[jt]s$`, "")
	dockerBuildCommand = jsre.MustCompile(`^docker build (?:-f ([\w./-]+) )?(?:-t [\w./:-]+ )?([\w./-]+)$`, "")
	dockerUnsafeText   = jsre.MustCompile(`\\\r?\n|<<|^[^\S\r\n\u2028\u2029]*#\s*(?:escape|syntax)\s*=`, "im")
	dockerLineBreak    = jsre.MustCompile(`\r?\n`, "")
	dockerInstruction  = jsre.MustCompile(`^([a-z]+)\s(.+)$`, "i")
	nodeImageName      = jsre.MustCompile(`^node(?=[:@\s]|$)`, "")
	dockerWhitespace   = jsre.MustCompile(`\s+`, "")
)

// dockerBuild is the result of localDockerBuild.
type dockerBuild struct {
	contextDirectory string
	dockerfile       string
}

// localDockerBuild: npm runs package scripts from the package directory, so this literal command establishes the
// build context. ok is false for undefined.
func localDockerBuild(command string, directory string) (dockerBuild, bool) {
	build := dockerBuildCommand.Exec(command)
	if build == nil {
		return dockerBuild{}, false
	}
	file, hasFile := build.Group(1)
	context, _ := build.Group(2)
	for _, name := range []string{context, file} {
		if name != "" && (strings.HasPrefix(name, "-") || nodepath.Posix.IsAbsolute(name)) {
			return dockerBuild{}, false
		}
	}
	contextDirectory := nodepath.Posix.Join(directory, context)
	dockerfile := nodepath.Posix.Join(contextDirectory, "Dockerfile")
	if hasFile && file != "" {
		dockerfile = nodepath.Posix.Join(directory, file)
	}
	for _, name := range []string{contextDirectory, dockerfile} {
		if name == ".." || strings.HasPrefix(name, "../") {
			return dockerBuild{}, false
		}
	}
	return dockerBuild{contextDirectory: contextDirectory, dockerfile: dockerfile}, true
}

// nodeTarget takes raw and workingDirectory as "" when the TS passes undefined (an empty working directory is falsy
// there too); ok is false for undefined.
func nodeTarget(raw string, hasRaw bool, workingDirectory string) (string, bool) {
	if !hasRaw {
		return "", false
	}
	var args any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return "", false
	}
	list, isList := args.([]any)
	if !isList || len(list) == 0 || list[0] != "node" {
		return "", false
	}
	if len(list) < 2 {
		return "", false
	}
	script, isString := list[1].(string)
	if !isString || !literalPath.Test(script) || strings.HasPrefix(script, "-") || !sourceScript.Test(script) {
		return "", false
	}
	if workingDirectory != "" || nodepath.Posix.IsAbsolute(script) {
		base := workingDirectory
		if base == "" {
			base = "/"
		}
		return nodepath.Posix.Resolve("", base, script), true
	}
	return "", false
}

// dockerNodeEntry: only trace explicit file copies. A RUN, ADD or unrecognised COPY may generate or replace
// previously copied files. text is nil when the TS passes undefined; ok is false for undefined.
func dockerNodeEntry(text *string, contextDirectory string, known *jskit.Set[string]) (string, bool) {
	if text == nil || *text == "" || dockerUnsafeText.Test(*text) {
		return "", false
	}
	files := map[string]string{}
	workingDirectory := ""
	nodeImage := false
	entrypoint, hasEntrypoint := "", false
	command, hasCommand := "", false
	for _, line := range dockerLineBreak.Split(*text) {
		instruction := dockerInstruction.Exec(jskit.Trim(line))
		if instruction == nil {
			continue
		}
		name, _ := instruction.Group(1)
		argumentsText, _ := instruction.Group(2)
		args := jskit.TrimStart(argumentsText)
		switch jskit.ToUpperCase(name) {
		case "FROM":
			files = map[string]string{}
			workingDirectory = ""
			nodeImage = nodeImageName.Test(args)
			entrypoint, hasEntrypoint = "", false
			command, hasCommand = "", false
		case "WORKDIR":
			if literalPath.Test(args) && nodepath.Posix.IsAbsolute(args) {
				workingDirectory = args
			} else {
				workingDirectory = ""
			}
		case "COPY":
			parts := dockerWhitespace.Split(args)
			allLiteral := true
			for _, part := range parts {
				if !literalPath.Test(part) || strings.HasPrefix(part, "-") {
					allLiteral = false
				}
			}
			if len(parts) != 2 || !allLiteral {
				files = map[string]string{}
				break
			}
			source, destination := parts[0], parts[1]
			local := nodepath.Posix.Join(contextDirectory, source)
			if nodepath.Posix.IsAbsolute(source) || containsSegment(source, "..") || !known.Has(local) ||
				(workingDirectory == "" && !nodepath.Posix.IsAbsolute(destination)) {
				files = map[string]string{}
				break
			}
			isDirectory := strings.HasSuffix(destination, "/") || destination == "."
			base := workingDirectory
			if base == "" {
				base = "/"
			}
			leaf := ""
			if isDirectory {
				leaf = nodepath.Posix.Basename(source)
			}
			files[nodepath.Posix.Resolve("", base, destination, leaf)] = local
		case "RUN", "ADD":
			files = map[string]string{}
		case "ENTRYPOINT":
			entrypoint, hasEntrypoint = args, true
		case "CMD":
			command, hasCommand = args, true
		}
	}
	raw, hasRaw := entrypoint, hasEntrypoint
	if !hasEntrypoint && nodeImage {
		raw, hasRaw = command, hasCommand
	}
	target, found := nodeTarget(raw, hasRaw, workingDirectory)
	if found && target != "" && !containsSegment(target, "node_modules") {
		entry, exists := files[target]
		return entry, exists
	}
	return "", false
}

// containsSegment is `value.split('/').includes(segment)`.
func containsSegment(value string, segment string) bool {
	for part := range strings.SplitSeq(value, "/") {
		if part == segment {
			return true
		}
	}
	return false
}
