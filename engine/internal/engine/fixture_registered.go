package engine

import (
	"encoding/json"
	"errors"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Registered direct functions: goldens of tests that call one rule function themselves (checkDockerfile, checkSecrets,
// checkMarkup, scan, ...). A unit registers the function with rule.RegisterDirect under the golden's entry name; the
// runner restores the recorded files, working directory and arguments and hands them over as a rule.DirectCall.

// registeredDirect is the function a unit registered for the golden's entry, under the checker of the analyzer that ran
// or of the checker the golden is filed under; nil when no unit ported it yet.
func registeredDirect(golden *fixtureGolden) *rule.Direct {
	if direct := rule.DirectFor(golden.Checker, golden.Entry); direct != nil {
		return direct
	}
	if golden.StoredChecker != "" {
		return rule.DirectFor(golden.StoredChecker, golden.Entry)
	}
	return nil
}

// asUnsupported turns the unsupported error of a direct function into the runner's.
func asUnsupported(err error) error {
	if fromRule, ok := errors.AsType[rule.UnsupportedError](err); ok {
		return unsupportedFixture{reason: fromRule.Reason}
	}
	return err
}

// callbackPolicy is the part of a golden's policy that is a settings function: what the scan's policy answers from. The
// rest, including the other functions a test passed (a resolver, a git listing), is the call's arguments.
func callbackPolicy(policy map[string]json.RawMessage) map[string]json.RawMessage {
	callbacks := map[string]json.RawMessage{}
	for key, value := range policy {
		var function recordedFunction
		if json.Unmarshal(value, &function) == nil && function.Name != "" && settingsFunctions[key] {
			callbacks[key] = value
		}
	}
	return callbacks
}

// wantsProgram says whether the test gave its function a type checker: the exporter records that as hasChecker, and a
// golden without the flag that names root files and a source target was a program call.
func wantsProgram(golden *fixtureGolden) bool {
	if raw, recorded := golden.Policy["hasChecker"]; recorded {
		return string(raw) == "true"
	}
	return len(golden.RootNames) > 0 && isSourceInput(golden.Target)
}

func replayRegisteredDirect(golden *fixtureGolden, layout *fixtureLayout, direct *rule.Direct) ([]*rule.Finding, error) {
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	recorded := map[string]string{}
	for name, text := range golden.Files {
		recorded[layout.absolute(name)] = text
	}
	for name, text := range golden.DiskFiles {
		if layout.relocated {
			break
		}
		if _, taken := recorded[layout.absolute(name)]; !taken {
			recorded[layout.absolute(name)] = text
		}
	}
	scripts := virtualScripts(layout, golden)
	for _, script := range scripts {
		recorded[script[0]] = script[1]
	}
	fileSystem := newFixtureFS(files)
	scan, err := fixtureScan(layout, fileSystem, golden.Config, callbackPolicy(golden.Policy))
	if err != nil {
		return nil, err
	}
	call := &rule.DirectCall{
		Scan:           scan,
		Entry:          golden.Entry,
		Checker:        golden.Checker,
		Compiler:       golden.Compiler,
		OriginalTarget: golden.Target,
		Root:           layout.root,
		ReportedAs:     golden.ReportedAs,
		Files:          recorded,
		Arguments:      golden.Policy,
	}
	if golden.Target != "" {
		call.Target = layout.absolute(golden.Target)
	}
	pillar := fixturePillars[golden.Checker]
	if golden.Target != "" && pillar != "" && isSourceInput(golden.Target) {
		var file *ast.SourceFile
		if wantsProgram(golden) {
			options, err := fixtureOptions(layout, golden.Compiler)
			if err != nil {
				return nil, err
			}
			rootNames := make([]string, 0, len(golden.RootNames))
			for _, name := range golden.RootNames {
				rootNames = append(rootNames, layout.absolute(name))
			}
			program, release, err := buildFixtureProgram(scan, fileSystem, options, rootNames, scripts)
			if err != nil {
				return nil, err
			}
			defer release()
			if file, err = fixtureSourceFile(program, call.Target); err != nil {
				return nil, err
			}
			call.Program = program
			call.Context = rule.NewContext(scan, program, file, pillar)
		} else if text, ok := files[call.Target]; ok {
			call.Context = rule.NewContext(scan, nil, parseFixtureFile(golden, call.Target, text), pillar)
		}
	}
	if call.Context != nil {
		call.Context.Reporter = rawReport
	}
	findings, err := direct.Run(call)
	if err != nil {
		return nil, asUnsupported(err)
	}
	return findings, nil
}
