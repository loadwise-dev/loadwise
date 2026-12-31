package fix

// Biome presentation of fixes. Biome formats whole files, so its result is kept only when every change lies in rows a
// fix wrote.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	allowBiomeVariable  = "LOADWISE_ALLOW_BIOME"
	biomeBinaryVariable = "BIOME_BINARY"
	biomeCallTimeout    = 5 * time.Second
	biomeOutputLimit    = 16 * 1024 * 1024
)

type biomeProject struct{ cwd, launcher, root string }

// projectBiome is the Biome installed for the folder with the nearest config, or nil. The nearer installation chooses
// the tool: a Prettier below Biome wins.
func projectBiome(folder, root string) *biomeProject {
	folder, err := observed.Realpath(folder)
	if err != nil {
		// A proposed new file can be in a folder that does not exist yet.
		return nil
	}
	if root, err = observed.Realpath(root); err != nil || !system.IsPathInsideOrEqual(root, folder) {
		return nil
	}
	launcher, configured := "", ""
	for directory := folder; ; directory = filepath.Dir(directory) {
		if launcher == "" {
			if exists(filepath.Join(directory, "node_modules", "prettier", "package.json")) {
				return nil
			}
			if candidate := filepath.Join(directory, "node_modules", "@biomejs", "biome", "bin", "biome"); exists(candidate) {
				launcher = candidate
			}
		}
		if configured == "" && (exists(filepath.Join(directory, "biome.json")) || exists(filepath.Join(directory, "biome.jsonc"))) {
			configured = directory
		}
		if configured != "" && launcher != "" {
			return &biomeProject{configured, launcher, root}
		}
		if system.FileKey(directory) == system.FileKey(root) || filepath.Dir(directory) == directory {
			return nil
		}
	}
}

// biomeExecutable is the native program of the package the launcher would start, found as Node finds a package from
// the launcher's folder.
func biomeExecutable(launcher string) string {
	platform, arch, program := runtime.GOOS, runtime.GOARCH, "biome"
	if platform == "windows" {
		platform, program = "win32", "biome.exe"
	}
	if arch == "amd64" {
		arch = "x64"
	}
	packages := []string{"cli-" + platform + "-" + arch}
	if platform == "linux" {
		// A glibc system can have musl installed beside it, so its loader alone does not rule the plain package out.
		if found, _ := observed.Glob("/lib/ld-musl-*"); len(found) > 0 {
			packages = []string{packages[0] + "-musl", packages[0]}
		}
	}
	for directory := filepath.Dir(launcher); ; directory = filepath.Dir(directory) {
		if candidate := biomeIn(directory, packages, program); candidate != "" {
			return candidate
		}
		if filepath.Dir(directory) == directory {
			return ""
		}
	}
}

func biomeIn(directory string, packages []string, program string) string {
	if filepath.Base(directory) == "node_modules" {
		return ""
	}
	for _, name := range packages {
		if candidate := filepath.Join(directory, "node_modules", "@biomejs", name, program); exists(candidate) {
			return candidate
		}
	}
	return ""
}

// acceptsFile reads Biome's report about one file: it formats the file and found nothing else wrong.
func acceptsFile(output []byte) bool {
	var report struct {
		Command string `json:"command"`
		Summary *struct {
			Changed   *float64 `json:"changed"`
			Unchanged *float64 `json:"unchanged"`
			Skipped   *float64 `json:"skipped"`
		} `json:"summary"`
		Diagnostics *[]struct {
			Category string `json:"category"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal(output, &report) != nil || report.Command != "format" || report.Summary == nil || report.Diagnostics == nil {
		return false
	}
	summary := report.Summary
	if summary.Changed == nil || summary.Unchanged == nil || *summary.Changed+*summary.Unchanged != 1 || summary.Skipped == nil || *summary.Skipped != 0 {
		return false
	}
	return !slices.ContainsFunc(*report.Diagnostics, func(diagnostic struct {
		Category string `json:"category"`
	}) bool {
		return diagnostic.Category != "format"
	})
}

// ownedRowDeltas is the change in height of each range, or false when a hunk leaves the ranges or has no single owner.
func ownedRowDeltas(ranges []edit.OwnedRange, hunks []edit.Hunk) ([]int, bool) {
	deltas := make([]int, len(ranges))
	index := 0
	for _, hunk := range hunks {
		insertion := hunk.Start == hunk.End
		for index < len(ranges) && (ranges[index].End < hunk.Start || !insertion && ranges[index].End == hunk.Start) {
			index++
		}
		if index == len(ranges) || ranges[index].Start > hunk.Start || ranges[index].End < hunk.End {
			return nil, false
		}
		// An insertion on a shared edge has no unique owner.
		if insertion && index+1 < len(ranges) && ranges[index+1].Start == hunk.Start {
			return nil, false
		}
		deltas[index] += len(hunk.Rows) - (hunk.End - hunk.Start)
	}
	return deltas, true
}

// limitedOutput fails a child that prints too much.
type limitedOutput struct{ bytes.Buffer }

func (output *limitedOutput) Write(chunk []byte) (int, error) {
	if output.Len()+len(chunk) > biomeOutputLimit {
		return 0, errors.New("the output is too large")
	}
	return output.Buffer.Write(chunk)
}

// runBiome is what `biome format` prints and its exit code.
func runBiome(ctx context.Context, executable, cwd, input string, args ...string) (output []byte, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, biomeCallTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, append([]string{"format"}, args...)...)
	system.HideWindow(command)
	system.ChildEnvironment(nil).Each(func(name, value string) { command.Env = append(command.Env, name+"="+value) })
	command.Dir, command.Stdin = cwd, strings.NewReader(input)
	stdout := &limitedOutput{}
	command.Stdout = stdout
	err = command.Run()
	var exited *exec.ExitError
	if errors.As(err, &exited) && ctx.Err() == nil {
		return stdout.Bytes(), exited.ExitCode(), nil
	}
	return stdout.Bytes(), 0, err
}

// format is the file in Biome's style; a file it must not or cannot format keeps its text.
func (project *biomeProject) format(ctx context.Context, input formatFile) formatResult {
	unchanged := formatResult{steps: []string{input.text}}
	if ctx.Err() != nil || os.Getenv(biomeBinaryVariable) != "" || !exists(input.file) {
		return unchanged
	}
	inside := func(path string) (string, bool) {
		physical, err := observed.Realpath(path)
		return physical, err == nil && system.IsPathInsideOrEqual(project.root, physical)
	}
	file, fileInside := inside(input.file)
	launcher, launcherInside := inside(project.launcher)
	if !fileInside || !launcherInside {
		return unchanged
	}
	// The package's JavaScript launcher starts the native program. Start that one directly, so a timeout stops it.
	executable, executableInside := inside(biomeExecutable(launcher))
	relative, err := filepath.Rel(project.cwd, file)
	if !executableInside || err != nil {
		return unchanged
	}
	// Biome ignores files.includes and VCS ignores on stdin. Ask it about the real path first.
	report, code, err := runBiome(ctx, executable, project.cwd, "", "--reporter=json", "--no-errors-on-unmatched", "--", relative)
	if err != nil || code != 0 && code != 1 || !acceptsFile(report) {
		return unchanged
	}
	output, code, err := runBiome(ctx, executable, project.cwd, input.text, "--stdin-file-path="+relative)
	formatted := system.DecodeUTF8(output)
	if err != nil || code != 0 || formatted == "" || formatted == input.text {
		return unchanged
	}
	hunks, compared := edit.LineHunks(edit.SplitRows(input.text), edit.SplitRows(formatted))
	if !compared {
		return unchanged
	}
	deltas, owned := ownedRowDeltas(input.ranges, hunks)
	if !owned {
		return unchanged
	}
	if syntaxError, err := introducedSyntax(input.file, input.text, formatted); err != nil || syntaxError != "" {
		return unchanged
	}
	return formatResult{steps: []string{formatted}, deltas: deltas}
}
