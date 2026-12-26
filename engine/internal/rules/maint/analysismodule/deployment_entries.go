package analysismodule

import (
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Most deployment paths are contextual because builds can remap paths. Only
// exact runtime entries with a known base directory count as imports.
var deploymentFields = map[string]string{
	"wrangler.toml": "main", "wrangler.json": "main", "wrangler.jsonc": "main",
	"serverless.yml": "handler", "serverless.yaml": "handler", "sst.config.ts": "handler",
	"ecosystem.config.cjs": "script", "ecosystem.config.js": "script",
	"lefthook.yml": "run", "lefthook.yaml": "run", "mise.toml": "run",
	"justfile": "", "Justfile": "", "deno.json": "tasks", "deno.jsonc": "tasks",
	"bunfig.toml": "preload", "knip.json": "entry", "knip.jsonc": "entry", "vercel.json": "functions",
}

func (references *documentReferences) collectDeploymentTargets(file, field, text, directory string, known *jskit.Set[string]) {
	if strings.HasSuffix(file, ".json") || strings.HasSuffix(file, ".jsonc") {
		parsed, diagnostics := tsoptions.ParseConfigFileTextToJson(file, tspath.Path(file), text)
		config, ok := asJSONObject(parsed)
		if !ok {
			return
		}
		if field == "main" && len(diagnostics) == 0 {
			if worker := wranglerModule(config, directory, known); worker != nil {
				references.worker = worker
				references.targets.Add(worker.To)
				return
			}
		}
		value := valueOf(config, field)
		var paths []string
		if field == "functions" {
			if functions, ok := asJSONObject(value); ok {
				paths = objectKeys(functions)
			}
		} else {
			paths = stringValues(value)
		}
		text = strings.Join(paths, "\n")
		field = ""
	}
	for raw := range strings.Lines(text) {
		line, _, _ := strings.Cut(raw, "#")
		line, _, _ = strings.Cut(line, "//")
		active := field == ""
		for _, word := range strings.FieldsFunc(line, func(char rune) bool {
			return strings.ContainsRune(" \t\r\n:=[]{}(),\"'", char)
		}) {
			if !active {
				active = word == field
				continue
			}
			if field == "handler" || field == "main" || field == "script" {
				active = false
			}
			if target, found := deploymentTarget(field, word, directory, known); found {
				references.targets.Add(target)
			}
		}
	}
}

// A complete Wrangler manifest loads the module relative to itself. A binding
// with script_name loads its class from a different Worker.
func wranglerModule(config jsonObject, directory string, known *jskit.Set[string]) *model.ModuleImport {
	main, _ := valueOf(config, "main").(string)
	name, _ := valueOf(config, "name").(string)
	date, _ := valueOf(config, "compatibility_date").(string)
	if strings.TrimSpace(name) == "" || !sourcePath.Test(main) || containsSegment(main, "..") {
		return nil
	}
	target := nodepath.Posix.Join(directory, main)
	if _, err := time.Parse(time.DateOnly, date); err != nil || !known.Has(target) {
		return nil
	}
	names := []string{"default"}
	if objects, ok := asJSONObject(valueOf(config, "durable_objects")); ok {
		bindings, _ := valueOf(objects, "bindings").([]any)
		for _, item := range bindings {
			binding, ok := asJSONObject(item)
			if !ok || binding.Has("script_name") {
				continue
			}
			class, _ := valueOf(binding, "class_name").(string)
			alias, _ := valueOf(binding, "name").(string)
			if class != "" && alias != "" {
				names = append(names, class)
			}
		}
	}
	return &model.ModuleImport{To: target, Names: model.ImportedNames{Names: names}}
}

func deploymentTarget(field, word, directory string, known *jskit.Set[string]) (string, bool) {
	if !strings.Contains(word, ".") {
		return "", false
	}
	base, handler := strings.CutSuffix(word, ".handler")
	if field != "handler" || !handler {
		return localScript(word, directory, known)
	}
	// A handler name omits the extension. Only one source may match.
	ts, hasTS := localScript(base+".ts", directory, known)
	js, hasJS := localScript(base+".js", directory, known)
	if hasTS == hasJS {
		return "", false
	}
	if hasTS {
		return ts, true
	}
	return js, true
}
