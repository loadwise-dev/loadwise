package corejsonreact

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestIsModernDefaultLibrary(t *testing.T) {
	for filename, want := range map[string]bool{
		"/lib.es2021.full.d.ts":          false,
		"lib.es2022.full.d.ts":           true,
		"C:\\ts\\LiB.EsNeXt.FuLL.d.ts":   true,
		"/vendorlib.es2023.full.d.ts":    false,
		"/lib.es20222.full.d.ts":         false,
		"/lib.es2022.full.d.ts.map":      false,
		"/lib.eſ2022.full.d.ts":          false,
		"/lİb.es2022.full.d.ts":          false,
		"/İstanbul/lib.es2022.full.d.ts": true,
	} {
		if got := isModernDefaultLibrary(filename); got != want {
			t.Errorf("isModernDefaultLibrary(%q) = %t, want %t", filename, got, want)
		}
	}
}

func TestSupportsErrorOptions(t *testing.T) {
	const config = "/tsconfig.json"
	const full = "/lib.esnext.full.d.ts"
	const errors = "/lib.es2022.error.d.ts"
	const lookalike = "/lİb.es2022.error.d.ts"
	for _, test := range []*struct {
		name    string
		options core.CompilerOptions
		files   []string
		want    bool
	}{
		{"modern", core.CompilerOptions{Target: core.ScriptTargetES2022}, []string{errors}, true},
		{"missing error library", core.CompilerOptions{Target: core.ScriptTargetES2022}, []string{full}, false},
		{"non-ASCII lookalike", core.CompilerOptions{Target: core.ScriptTargetES2022}, []string{lookalike}, false},
		{"old target", core.CompilerOptions{Target: core.ScriptTargetES2021, ConfigFilePath: config}, []string{full, errors}, false},
		{"inferred", core.CompilerOptions{ConfigFilePath: config}, []string{errors, full}, true},
		{"explicit empty lib", core.CompilerOptions{ConfigFilePath: config, Lib: []string{}}, []string{full, errors}, false},
		{"no config", core.CompilerOptions{}, []string{full, errors}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fileSystem := vfstest.FromMap(map[string]string{full: "", errors: "", lookalike: ""}, true)
			test.options.NoLib = core.TSTrue
			program := compiler.NewProgram(compiler.ProgramOptions{
				Config:         tsoptions.NewParsedCommandLine(&test.options, test.files, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
				Host:           compiler.NewCompilerHost("/", fileSystem, "/", nil, nil),
				SingleThreaded: core.TSTrue,
			})
			context := &rule.Context{Program: &rule.Program{TS: program, Options: &test.options}}
			if got := supportsErrorOptions(context); got != test.want {
				t.Errorf("supportsErrorOptions = %t, want %t", got, test.want)
			}
		})
	}
}
