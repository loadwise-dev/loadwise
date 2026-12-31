package fix

// The edits as a patch Git itself writes, so it quotes names and spells newline markers. It works on copies in a folder
// of its own and never sees the project's repository.

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const patchOutputLimit = 64 * 1024 * 1024

// inheritedGitSettings can carry a caller's repository or local configuration into the scratch diff.
var inheritedGitSettings = map[string]bool{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_COMMON_DIR": true, "GIT_CONFIG": true, "GIT_CONFIG_COUNT": true,
	"GIT_CONFIG_PARAMETERS": true, "GIT_DIFF_OPTS": true, "GIT_DIR": true, "GIT_GRAFT_FILE": true,
	"GIT_IMPLICIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_NO_REPLACE_OBJECTS": true,
	"GIT_OBJECT_DIRECTORY": true, "GIT_PREFIX": true, "GIT_REPLACE_REF_BASE": true, "GIT_SHALLOW_FILE": true,
	"GIT_WORK_TREE": true,
}

func patchEnvironment() []string {
	var environment []string
	system.ChildEnvironment(nil).Each(func(name, value string) {
		if upper := strings.ToUpper(name); !inheritedGitSettings[upper] && upper != "GIT_ATTR_NOSYSTEM" {
			environment = append(environment, name+"="+value)
		}
	})
	return append(environment, "GIT_ATTR_NOSYSTEM=1")
}

func stageText(root, name string, text *string) error {
	if text == nil {
		return nil
	}
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		return err
	}
	staged, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	_, err = staged.WriteString(*text)
	return errors.Join(err, staged.Close())
}

// Patch is the updates as a Git patch against the directory.
func Patch(updates []fixwrite.Edit, directory string) (string, error) {
	if len(updates) == 0 {
		return "", nil
	}
	root, err := fixwrite.RealTarget(directory)
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "loadwise-patch-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	for _, side := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(scratch, side), 0o777); err != nil {
			return "", err
		}
	}
	attributes := filepath.Join(scratch, "attributes")
	if err := os.WriteFile(attributes, nil, 0o666); err != nil {
		return "", err
	}
	for _, update := range updates {
		relative, err := filepath.Rel(root, update.File)
		if err != nil || !filepath.IsLocal(relative) || relative == "." {
			return "", errors.New("Cannot export a patch outside the selected project: " + update.File)
		}
		if err := errors.Join(stageText(filepath.Join(scratch, "a"), relative, update.Before),
			stageText(filepath.Join(scratch, "b"), relative, update.After)); err != nil {
			return "", err
		}
	}
	return scratchDiff(scratch, attributes)
}

type patchOutput struct {
	contents bytes.Buffer
	exceeded bool
}

func (output *patchOutput) Write(chunk []byte) (int, error) {
	if output.contents.Len()+len(chunk) > patchOutputLimit {
		output.exceeded = true
		return 0, errors.New("the patch is too large")
	}
	return output.contents.Write(chunk)
}

func scratchDiff(scratch, attributes string) (string, error) {
	const failed = "Could not generate a Git patch: "
	git := system.GitExecutable(scratch)
	if git == "" {
		return "", errors.New(failed + "git must be on PATH.")
	}
	// Even a global diff filter must not run.
	command := exec.Command(git, "--no-optional-locks", "-c", "core.fsmonitor=false", "--no-pager",
		"-c", "core.autocrlf=false", "-c", "core.attributesFile="+attributes,
		"diff", "--no-index", "--no-prefix", "--unified=3", "--binary", "--no-ext-diff", "--no-textconv", "--no-color", "--", "a", "b")
	system.HideWindow(command)
	stdout, stderr := &patchOutput{}, &patchOutput{}
	command.Dir, command.Env, command.Stdout, command.Stderr = scratch, patchEnvironment(), stdout, stderr
	err := command.Run()
	var exited *exec.ExitError
	switch {
	case stdout.exceeded:
		return "", errors.New(failed + "it is larger than 64 MiB.")
	case errors.As(err, &exited) && exited.ExitCode() != 1:
		return "", errors.New(failed + strings.TrimSpace(system.DecodeUTF8(stderr.contents.Bytes())))
	case err != nil && exited == nil:
		return "", errors.New(failed + err.Error())
	}
	return stdout.contents.String(), nil
}
