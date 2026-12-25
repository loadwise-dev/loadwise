package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/migrationscli"
)

func TestAMistypedOptionIsNamedWithTheHelpToRead(t *testing.T) {
	root := t.TempDir()
	migrations := func(args []string) string {
		return migrationscli.Run(migrationscli.Options{Cwd: root, Args: args}).Stderr
	}
	contracts := func(args []string) string { return contractsCommand(root, args).Stderr }
	dockerfile := func(args []string) string { return dockerfileCommand(root, args).Stderr }
	for _, test := range []struct {
		command string
		run     func([]string) string
		typed   string
		want    string
	}{
		{"rel migrations", migrations, "--bogus", "Unknown option --bogus."},
		{"rel migrations", migrations, "--dialct", "Unknown option --dialct. Did you mean --dialect?"},
		{"rel migrations", migrations, "-x", "Unknown option -x."},
		{"rel contracts", contracts, "--bogus", "Unknown option --bogus."},
		{"rel contracts", contracts, "--all-findings", "Unknown option --all-findings."},
		{"sec dockerfile", dockerfile, "-x", "Unknown option -x."},
	} {
		want := test.want + " Run loadwise " + test.command + " --help for the options.\n"
		if got := test.run([]string{test.typed}); got != want {
			t.Errorf("%s %s: %q, want %q", test.command, test.typed, got, want)
		}
	}
}

func TestDockerfileWithoutAPathIsNoCrash(t *testing.T) {
	result := dockerfileCommand(t.TempDir(), nil)
	if result.Code != 2 || result.Stderr != "Pass at least one Dockerfile.\n" || strings.Contains(result.Stderr, checkrun.UnexpectedErrorNote) {
		t.Errorf("%+v", result)
	}
}

// Another mistake on the same command line keeps its own words.
func TestContractsRenamesOnlyTheUnknownOption(t *testing.T) {
	result := contractsCommand(t.TempDir(), []string{"--format", "--all-findings"})
	if want := "Unknown option --format. Run loadwise rel contracts --help for the options.\n"; result.Stderr != want {
		t.Errorf("%q, want %q", result.Stderr, want)
	}
}

func TestMigrationsNameABaselineThatIsAFolder(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, "migrations/001.sql", "SELECT 1;\n")
	result := migrationscli.Run(migrationscli.Options{Cwd: root, Args: []string{"--dialect", "postgres", "--baseline", "migrations"}})
	want := "The migration baseline path is a folder: " + filepath.Join(root, "migrations") + ". Pass --baseline with the path of a JSON file.\n"
	if result.Code != 2 || result.Stderr != want {
		t.Errorf("%+v, want %q", result, want)
	}
}
