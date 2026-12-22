package checkrun

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// readerSource has one performance finding, and imports that are not installed.
func readerSource(imports, caught string) string {
	return imports + "import { readFileSync } from 'node:fs';\nexport async function read(filename: string) {\n" +
		"  try {\n    return readFileSync(filename);\n  } catch (" + caught + ") {\n    throw new Error('read failed');\n  }\n}\n"
}

// splitProject has enough files for one config to be scanned in two parts, with findings and unparsed files in both.
func splitProject() map[string]string {
	files := map[string]string{
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"NodeNext","jsx":"preserve","strict":true,` +
			`"types":["missing-loadwise-types"]}}`,
		"src/z-first.ts": readerSource("import 'redis'; import 'pg';\n", "firstFailure"),
		"z-invalid.ts":   "const bad = ;\n",
		"a-second.ts":    readerSource("import 'pg'; import 'mysql2';\n", "secondFailure"),
		"a-invalid.ts":   "\nconst bad = ;\n",
	}
	for index := range 512 {
		files[fmt.Sprintf("module-%d.ts", index)] = "export {};\n"
	}
	return files
}

// skippedNames drops the reasons, which hold the temporary folder of each run.
func skippedNames(run layoutRun) []string {
	names := []string{}
	for _, skipped := range run.report.SkippedFiles {
		names = append(names, filepath.ToSlash(skipped.File))
	}
	return names
}

// Scanning programs at once, or one config in parts, prints what scanning one at a time prints.
func TestConcurrentProgramsReportWhatASerialScanReports(t *testing.T) {
	serial := runLayout(t, splitProject(), "perf", "-p", "tsconfig.json", "--concurrency", "off")
	for _, note := range []string{"type libraries not installed (missing-loadwise-types)", "a-invalid.ts(2,13)", "z-invalid.ts(1,13)"} {
		if strings.Count(serial.stderr, note) != 1 {
			t.Fatalf("note %q: %s", note, serial.stderr)
		}
	}
	if serial.report.ScannedFiles != 514 || len(serial.report.SkippedFiles) != 2 || len(serial.found()) < 2 {
		t.Fatalf("serial: %d files, skipped %v, %v", serial.report.ScannedFiles, serial.report.SkippedFiles, serial.found())
	}
	split := runLayout(t, splitProject(), "perf", "-p", "tsconfig.json", "--concurrency", "2")
	if split.stderr != serial.stderr || split.code != serial.code || !slices.Equal(split.found(), serial.found()) ||
		!slices.Equal(skippedNames(split), skippedNames(serial)) ||
		split.report.ScannedFiles != serial.report.ScannedFiles {
		t.Errorf("split: %v\n%s\nserial: %v\n%s", split.found(), split.stderr, serial.found(), serial.stderr)
	}
}

// A config the compiler refuses is skipped the same way however many programs are scanned at once.
func TestAProgramErrorSkipsAConcurrentScanLikeASerialOne(t *testing.T) {
	files := map[string]string{"tsconfig.json": `{"files":[],"references":[{"path":"./first"},{"path":"./second"},{"path":"./third"}]}`}
	for _, folder := range []string{"first", "second", "third"} {
		files[folder+"/tsconfig.json"] = `{"compilerOptions":{"target":"ES2022","strict":true},"include":["src"]}`
		files[folder+"/src/index.ts"] = "export const value = 1;\n"
	}
	files["second/tsconfig.json"] = `{"compilerOptions":{"jsx":"preserve","jsxFactory":"h","reactNamespace":"R"},"include":["src"]}`
	for _, concurrency := range []string{"off", "3"} {
		run := runLayout(t, files, "perf", "-p", ".", "--concurrency", concurrency)
		if run.code != 2 || run.report.ScannedFiles != 2 || len(run.report.SkippedFiles) != 1 ||
			!strings.Contains(run.report.SkippedFiles[0].Reason, "reactNamespace") {
			t.Errorf("concurrency %s: code %d, %d files, skipped %v", concurrency, run.code, run.report.ScannedFiles, run.report.SkippedFiles)
		}
	}
}
