package jsxruntime

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
)

// nearestOptions holds the options of the config that governs each folder, or nil.
var nearestOptions = rule.NewKey[map[string]*core.CompilerOptions]("jsxruntime.nearestOptions")

// Options are the compiler options that decide the file's JSX runtime. A scan from a workspace root uses the root's
// config, which leaves the runtime to each package, so the package's own config answers when the root's does not.
func Options(context *rule.Context) *core.CompilerOptions {
	if context.Program == nil || context.Program.Options == nil {
		return &core.CompilerOptions{}
	}
	configured := jsxOptions(context.Program.Options)
	if configured.JsxFactory != "" || configured.JsxImportSource != "" {
		return configured
	}
	byFolder := nearestOptions.InProgram(context.Program, func() map[string]*core.CompilerOptions {
		return map[string]*core.CompilerOptions{}
	})
	nearest := optionsAbove(context, tspath.GetDirectoryPath(context.File.FileName()), byFolder)
	if nearest == nil || nearest.JsxFactory == "" && nearest.JsxImportSource == "" {
		return configured
	}
	return nearest
}

func jsxOptions(options *core.CompilerOptions) *core.CompilerOptions {
	return &core.CompilerOptions{Jsx: options.Jsx, JsxFactory: options.JsxFactory, JsxImportSource: options.JsxImportSource}
}

func optionsAbove(context *rule.Context, folder string, byFolder map[string]*core.CompilerOptions) *core.CompilerOptions {
	if known, read := byFolder[folder]; read {
		return known
	}
	var found *core.CompilerOptions
	files := context.FS()
	parent := tspath.GetDirectoryPath(folder)
	if config := tspath.CombinePaths(folder, "tsconfig.json"); files.FileExists(config) {
		found = readJSXOptions(files, config)
	} else if parent != folder && !files.DirectoryExists(tspath.CombinePaths(folder, ".git")) {
		found = optionsAbove(context, parent, byFolder)
	}
	byFolder[folder] = found
	return found
}

// configHost lists no files, because only the options of the config matter.
type configHost struct {
	files  vfs.FS
	folder string
}

func (host configHost) FS() vfs.FS                  { return host.files }
func (host configHost) GetCurrentDirectory() string { return host.folder }

func readJSXOptions(files vfs.FS, config string) *core.CompilerOptions {
	unlisted := wrapvfs.Wrap(files, wrapvfs.Replacements{GetAccessibleEntries: func(string) vfs.Entries { return vfs.Entries{} }})
	host := configHost{unlisted, tspath.GetDirectoryPath(config)}
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(config, &core.CompilerOptions{}, nil, host, nil)
	if parsed == nil {
		return nil
	}
	return jsxOptions(parsed.CompilerOptions())
}
