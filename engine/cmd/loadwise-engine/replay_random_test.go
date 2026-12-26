package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// randomRounds is the length of the randomized test in the suite. randomRoundsVariable asks for a longer run
	// and randomSeedVariable repeats one.
	randomRounds         = 8
	randomRoundsVariable = "LOADWISE_REPLAY_TEST_ROUNDS"
	randomSeedVariable   = "LOADWISE_REPLAY_TEST_SEED"
	maxParameters        = 8
	maxRandomFiles       = 9
)

// randomProject is a generated project and the names of its source files.
type randomProject struct {
	*replayFixture
	random   *rand.Rand
	files    []string
	created  int
	tracked  bool
	polyglot bool
}

func (project *randomProject) pick(count int) int {
	return project.random.IntN(count)
}

func (project *randomProject) chance(percent int) bool {
	return project.random.IntN(100) < percent
}

// module is a JavaScript file with a random number of findings: functions with too many parameters, locals nobody
// reads and, by what it requires, other files that are or are not referenced.
func (project *randomProject) module() string {
	var source strings.Builder
	for _, other := range project.files {
		if strings.HasSuffix(other, ".js") && project.chance(25) {
			name := strings.TrimSuffix(other[strings.LastIndex(other, "/")+1:], ".js")
			fmt.Fprintf(&source, "const %s = require(\"../%s\");\n", name, strings.TrimSuffix(other, ".js"))
		}
	}
	exported := []string{}
	for index := range 1 + project.pick(3) {
		parameters := make([]string, 1+project.pick(maxParameters))
		for position := range parameters {
			parameters[position] = "value" + strconv.Itoa(position)
		}
		name := "work" + strconv.Itoa(index)
		fmt.Fprintf(&source, "function %s(%s) {\n", name, strings.Join(parameters, ", "))
		if project.chance(50) {
			fmt.Fprintf(&source, "  const local%d = %d;\n", index, project.pick(1000))
		}
		fmt.Fprintf(&source, "  return %s;\n}\n\n", strings.Join(parameters, " + "))
		exported = append(exported, name)
	}
	fmt.Fprintf(&source, "module.exports = { %s };\n", strings.Join(exported, ", "))
	return source.String()
}

// script is a Python file, which ast-grep checks.
func (project *randomProject) script() string {
	parameters := make([]string, 1+project.pick(maxParameters))
	for position := range parameters {
		parameters[position] = "value" + strconv.Itoa(position)
	}
	body := "    return " + parameters[0] + "\n"
	if project.chance(40) {
		body = "    import pdb\n    pdb.set_trace()\n" + body
	}
	return "def work(" + strings.Join(parameters, ", ") + "):\n" + body
}

// add writes a new source file and remembers its name.
func (project *randomProject) add() {
	project.created++
	folder := []string{"src", "lib", "src/deep"}[project.pick(3)]
	name, content := fmt.Sprintf("%s/part%d.js", folder, project.created), ""
	if project.polyglot && project.chance(25) {
		name, content = fmt.Sprintf("%s/script%d.py", folder, project.created), project.script()
	} else {
		content = project.module()
	}
	project.write(name, content)
	project.files = append(project.files, name)
}

// toggle writes a file, or removes it when it is there.
func (project *randomProject) toggle(name string, content string) {
	if _, err := os.Stat(project.path(name)); err == nil {
		project.remove(name)
		return
	}
	project.write(name, content)
}

// edit makes one random change and says what it was.
func (project *randomProject) edit() string {
	file := ""
	if len(project.files) > 0 {
		file = project.files[project.pick(len(project.files))]
	}
	rewritten := func() string {
		if strings.HasSuffix(file, ".py") {
			return project.script()
		}
		return project.module()
	}
	switch choice := project.pick(13); {
	case choice == 0 && file != "":
		project.write(file, rewritten())
		return "rewrote " + file
	case choice == 1 && file != "":
		content := project.read(file)
		changed := strings.Replace(content, "const local", "const LOCAL", 1)
		if changed == content {
			changed = strings.Replace(content, "const LOCAL", "const local", 1)
		}
		if changed == content {
			return "left " + file + " alone"
		}
		project.keepTimes(file, changed)
		return "changed " + file + " keeping its size and modification time"
	case choice == 2 && len(project.files) < maxRandomFiles:
		project.add()
		return "added " + project.files[len(project.files)-1]
	case choice == 3 && len(project.files) > 2:
		project.remove(file)
		project.files = slices.DeleteFunc(project.files, func(name string) bool { return name == file })
		return "deleted " + file
	case choice == 4 && file != "":
		renamed := strings.Replace(file, "part", "moved", 1)
		if renamed == file {
			renamed = strings.Replace(file, "moved", "part", 1)
		}
		if renamed == file {
			return "left " + file + " alone"
		}
		project.rename(file, renamed)
		project.files[slices.Index(project.files, file)] = renamed
		return "renamed " + file + " to " + renamed
	case choice == 5 && file != "":
		project.toggle(".gitignore", file+"\n")
		return "toggled a .gitignore that names " + file
	case choice == 6 && project.tracked:
		project.git("add", "-A")
		if project.chance(50) {
			project.git("commit", "-q", "--allow-empty", "-m", "round")
			return "committed everything"
		}
		return "added everything to the index"
	case choice == 7:
		project.toggle("tsconfig.json", `{"compilerOptions":{"allowJs":true,"checkJs":false},"include":["src","lib"]}`+"\n")
		return "toggled tsconfig.json"
	case choice == 8 && file != "":
		project.toggle("loadwise.config.json", `{"ignore":["`+file+`"]}`+"\n")
		return "toggled a Loadwise config that ignores " + file
	case choice == 9:
		project.toggle(project.home+"/package.json", `{"name":"above","private":true}`+"\n")
		return "toggled a package.json above the project"
	case choice == 10 && file != "":
		now := time.Now()
		if err := os.Chtimes(project.path(file), now, now); err != nil {
			project.t.Fatal(err)
		}
		return "touched " + file
	case choice == 11 && file != "":
		project.write(file, project.read(file))
		return "rewrote " + file + " with the same bytes"
	case choice == 12:
		project.toggle("src/deep/empty/.keep", "")
		return "toggled a folder"
	}
	return "nothing"
}

// The randomized guard against a stale replay: whatever changes between two checks, a check with replay on must
// print what a scan with every cache off prints. Each kind of arguments has its own stored result, so most results
// lie in the store through several changes before their check comes around again.
func TestRandomEditsNeverReplayAStaleResult(t *testing.T) {
	rounds, seed := randomRounds, uint64(time.Now().UnixNano())
	if configured, err := strconv.Atoi(os.Getenv(randomRoundsVariable)); err == nil && configured > 0 {
		rounds = configured
	}
	if configured, err := strconv.ParseUint(os.Getenv(randomSeedVariable), 10, 64); err == nil {
		seed = configured
	}
	t.Logf("%d rounds; repeat with %s=%d", rounds, randomSeedVariable, seed)
	project := &randomProject{replayFixture: newReplayFixture(t), random: rand.New(rand.NewPCG(seed, seed))}
	project.polyglot = project.installAstGrep()
	for _, name := range []string{"src/app.js", "src/util.js"} {
		project.files = append(project.files, name)
	}
	for range 3 {
		project.add()
	}
	if project.tracked = project.chance(70); project.tracked {
		project.commit()
	}
	arguments := [][]string{nil, {"--json"}, {"--only", "maint"}, {"src"}}
	chosen := arguments[0]
	replays, checks := 0, 0
	for round := range rounds {
		changes := []string{}
		if project.chance(75) {
			for range 1 + project.pick(3) {
				changes = append(changes, project.edit())
			}
			chosen = arguments[project.pick(len(arguments))]
		}
		fresh := project.fresh(chosen...)
		// The check is made twice: the second one finds the result of the first in the store, unless the changes
		// were too new for it to be stored.
		for range 2 {
			result := project.check(chosen...)
			checks++
			if result.replayed {
				replays++
			}
			if result.output() != fresh.output() {
				t.Fatalf("round %d after %q: check %v (replayed: %v, notes: %q) differs from a fresh scan.\n=== check\n%s\n=== fresh scan\n%s",
					round, changes, chosen, result.replayed, result.notes, result.output(), fresh.output())
			}
		}
	}
	t.Logf("%d of %d checks were replayed", replays, checks)
	if replays == 0 {
		t.Error("no check was replayed, so the test compared nothing")
	}
}
