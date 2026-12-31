package edithook

// Each agent tool sends its own hook payload and reads its own response shape. The checks and the feedback text are the
// same for every tool; an adapter only finds the edited files and wraps the text.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

type adapter struct {
	// characterLimit counts UTF-16 units; zero means the default byte budget.
	characterLimit int
	editedFiles    func(input jsv.Value) []jsv.Value
	envelope       func(feedback string) *jsv.Object
}

// Cline reports every tool; only tools that change files are checked.
var clineEditTool = regexp.MustCompile(`(?i)edit|write|replace|patch|create`)

var (
	patchLine   = regexp.MustCompile(`\r?\n`)
	patchHeader = regexp.MustCompile(`^\*\*\* (Add File|Update File|Delete File|Move to): (.+)$`)
)

// patchedFiles reads the files of an apply-patch text. As in Codex's parser, a leading space inside an update hunk marks
// a context line, so only an unindented line is a header there; elsewhere the line is trimmed before matching.
func patchedFiles(patch jsv.Value) []jsv.Value {
	content, ok := patch.(string)
	if !ok {
		return nil
	}
	files := []jsv.Value{}
	inUpdateHunk := false
	for _, line := range patchLine.Split(content, -1) {
		candidate := jskit.Trim(line)
		if inUpdateHunk {
			candidate = jskit.TrimEnd(line)
		}
		header := patchHeader.FindStringSubmatch(candidate)
		// The dot of JavaScript stops at these line breaks.
		if header == nil || strings.ContainsAny(header[2], "\r\u2028\u2029") {
			continue
		}
		kind, path := header[1], header[2]
		if kind == "Move to" {
			if !inUpdateHunk {
				continue
			}
			if len(files) > 0 {
				files = files[:len(files)-1]
			}
		} else {
			inUpdateHunk = kind == "Update File"
			if kind == "Delete File" {
				continue
			}
		}
		// Codex keeps a path's leading spaces, so ' src/a.ts' and 'src/a.ts' stay distinct files.
		files = append(files, path)
	}
	return files
}

// parseToolInput is the arguments object, which Copilot sometimes sends as a JSON string.
func parseToolInput(value jsv.Value) jsv.Value {
	if content, ok := value.(string); ok {
		parsed, err := jsv.Parse(content)
		if err != nil {
			return nil
		}
		value = parsed
	}
	switch value.(type) {
	case *jsv.Object, []any:
		return value
	}
	return nil
}

func editedPath(toolInput jsv.Value) []jsv.Value {
	return []jsv.Value{coalesce(property(toolInput, "file_path"), property(toolInput, "path"),
		property(toolInput, "filePath"), property(toolInput, "target_file"))}
}

func object(members ...jsv.Member) *jsv.Object { return jsv.NewObject(members...) }

func member(key string, value any) jsv.Member { return jsv.Member{Key: key, Value: value} }

func postToolUse(feedback string) *jsv.Object {
	return object(member("hookSpecificOutput", object(member("hookEventName", "PostToolUse"), member("additionalContext", feedback))))
}

func toolInputFiles(fields ...string) func(jsv.Value) []jsv.Value {
	return func(input jsv.Value) []jsv.Value {
		values := []jsv.Value{}
		for _, field := range fields {
			values = append(values, property(input, field))
		}
		return editedPath(parseToolInput(coalesce(values...)))
	}
}

func clineTool(name jsv.Value) bool { return clineEditTool.MatchString(jsString(name)) }

var adapters = map[string]adapter{
	// https://code.claude.com/docs/en/hooks (PostToolUse). Copilot can also run this hook from .claude/settings.json.
	"claude": {
		editedFiles: toolInputFiles("tool_input", "toolArgs"),
		envelope: func(feedback string) *jsv.Object {
			return object(member("decision", "block"), member("reason", feedback))
		},
	},
	// https://github.com/google-gemini/gemini-cli/blob/main/docs/hooks/reference.md (AfterTool)
	"gemini": {
		editedFiles: func(input jsv.Value) []jsv.Value {
			return []jsv.Value{property(property(input, "tool_input"), "file_path")}
		},
		envelope: func(feedback string) *jsv.Object {
			return object(member("hookSpecificOutput", object(member("additionalContext", feedback))))
		},
	},
	// https://docs.github.com/en/copilot/reference/hooks-reference (postToolUse)
	"copilot": {
		editedFiles: toolInputFiles("toolArgs", "tool_input"),
		envelope:    func(feedback string) *jsv.Object { return object(member("additionalContext", feedback)) },
	},
	// https://docs.grok.com/build/agents-window/hooks (postToolUse; its path key is undocumented)
	"cursor": {
		editedFiles: toolInputFiles("tool_input"),
		envelope:    func(feedback string) *jsv.Object { return object(member("additional_context", feedback)) },
	},
	// https://docs.devin.ai/cli/extensibility/hooks/lifecycle-hooks (PostToolUse; its path key is undocumented)
	"devin": {
		editedFiles: func(input jsv.Value) []jsv.Value {
			toolInput := parseToolInput(property(input, "tool_input"))
			if direct := editedPath(toolInput)[0]; jsv.Truthy(direct) {
				return []jsv.Value{direct}
			}
			values := []jsv.Value{}
			switch fields := toolInput.(type) {
			case *jsv.Object:
				for _, field := range fields.Members() {
					values = append(values, patchedFiles(field.Value)...)
				}
			case []any:
				for _, item := range fields {
					values = append(values, patchedFiles(item)...)
				}
			}
			return values
		},
		envelope: postToolUse,
	},
	// Cline CLI and SDK: https://github.com/cline/cline (sdk/examples/hooks/README.md)
	"cline-cli": {
		characterLimit: clineContextCharacters,
		editedFiles: func(input jsv.Value) []jsv.Value {
			result := property(input, "tool_result")
			if !clineTool(property(result, "name")) {
				return nil
			}
			return editedPath(parseToolInput(property(result, "input")))
		},
		envelope: func(feedback string) *jsv.Object { return object(member("context", feedback)) },
	},
	// Cline VS Code extension: https://github.com/cline/cline (.clinerules/hooks/README.md)
	"cline": {
		characterLimit: clineContextCharacters,
		editedFiles: func(input jsv.Value) []jsv.Value {
			call := property(input, "postToolUse")
			if !clineTool(coalesce(property(call, "tool"), property(call, "toolName"))) {
				return nil
			}
			return editedPath(parseToolInput(property(call, "parameters")))
		},
		envelope: func(feedback string) *jsv.Object {
			return object(member("cancel", false), member("contextModification", feedback))
		},
	},
	// https://developers.openai.com/codex/hooks (PostToolUse)
	"codex": {
		editedFiles: func(input jsv.Value) []jsv.Value {
			return patchedFiles(property(property(input, "tool_input"), "command"))
		},
		envelope: postToolUse,
	},
}
