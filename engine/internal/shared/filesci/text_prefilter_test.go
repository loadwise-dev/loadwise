package filesci

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

const tokenPattern = `-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----|gh[pousr]_[A-Za-z0-9]{6,}|SG\.[A-Za-z0-9_-]{4,}\.[a-z]+|` +
	`sk-[A-Za-z0-9]{4}T3[A-Z]{2}|SK[0-9a-f]{6}|sk-ant-(api|admin)[0-9]{2}-x|xox[ab]-[0-9]{3,5}`

// rawTextDisk is the disk with the raw reads of the engine's file system.
type rawTextDisk struct{ vfs.FS }

func (rawTextDisk) RawText(path string, _ *[]byte, limit int64) ([]byte, bool) {
	text, err := os.ReadFile(path)
	return text, err == nil && int64(len(text)) <= limit
}

func TestPrefilterMatchesAsTheWholePatternDoes(t *testing.T) {
	filter := newTextPrefilter(tokenPattern)
	if filter == nil {
		t.Fatal("no prefilter")
	}
	whole := regexp.MustCompile(tokenPattern)
	pieces := []string{"-", "-----BEGIN ", "RSA ", "PRIVATE KEY", " BLOCK", "-----", "gh", "p_", "o_", "abc123", "SG", ".", "sk-", "ant-",
		"api", "admin", "03", "-x", "T3BL", "SK", "09af", "xox", "a-", "b-", "123", "\n", "\x00", "\xff", "é", " "}
	random := rand.New(rand.NewSource(1))
	matched := 0
	for range 200_000 {
		var text strings.Builder
		for range random.Intn(9) {
			text.WriteString(pieces[random.Intn(len(pieces))])
		}
		want := whole.MatchString(text.String())
		if got := filter.canMatch([]byte(text.String())); got != want {
			t.Fatalf("canMatch(%q) = %v, want %v", text.String(), got, want)
		}
		if want {
			matched++
		}
	}
	if matched < 1000 {
		t.Fatalf("only %d texts matched", matched)
	}
}

func TestPrefilterByteWindowsMaySplitUTF8(t *testing.T) {
	for _, pattern := range []string{"ab😀xyz", "abcdefg😀xyz"} {
		filter := newTextPrefilter(pattern)
		if filter == nil || !filter.canMatch([]byte(" "+pattern)) || filter.canMatch([]byte(strings.ReplaceAll(pattern, "😀", "😁"))) {
			t.Errorf("byte prefilter disagrees with literal %q", pattern)
		}
	}
}

func TestPatternsWithoutLiteralStartsHaveNoPrefilter(t *testing.T) {
	for _, pattern := range []string{"needle|[a-z]+", "ab", "(?i)needle", ".*needle", "(needle)?", "("} {
		if newTextPrefilter(pattern) != nil {
			t.Errorf("%q has a prefilter", pattern)
		}
	}
}

// Git alone knows which files it treats as text and which text it reads, so the search must answer as git does.
func TestPrefilteredSearchAnswersAsGitDoes(t *testing.T) {
	token := "ghp_abcdef123"
	files := map[string]string{
		".gitattributes": "*.forced diff\n*.hidden -diff\n",
		"plain.txt":      "key " + token, "source.ts": "const key = '" + token + "'", "none.txt": "nothing", "empty.txt": "",
		"binary.bin": "\x00" + token, "binary.forced": "\x00" + token, "text.hidden": token,
		"utf16.ts": "\xff\xfea\x00" + token, "marked.ts": "\xff\xfe" + token + token, "[odd] name.txt": token,
		"large.txt": strings.Repeat("filler\n", maxPrefilterBytes/7+1) + token,
		"gone.txt":  token,
	}
	root, git := repository(t, files)
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	search := func() []string {
		listed := ListProjectFiles(osvfs.FS(), root, nil, false)
		found := SearchTrackedText(rawTextDisk{osvfs.FS()}, root, tokenPattern, listed)
		if found == nil {
			t.Fatal("the search failed")
		}
		return relativeSorted(root, found.Values())
	}
	expected := func() []string {
		names := strings.Split(strings.TrimRight(git("grep", "-I", "-l", "-z", "-E", "-e", tokenPattern, "--", "."), "\x00"), "\x00")
		slices.Sort(names)
		return names
	}
	if got, want := search(), expected(); !slices.Equal(got, want) || len(want) < 5 {
		t.Errorf("found %q, git finds %q", got, want)
	}
	// Git now reads the committed text of this file, whatever is on disk.
	git("update-index", "--assume-unchanged", "plain.txt")
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte("nothing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := search(), expected(); !slices.Equal(got, want) || !slices.Contains(want, "plain.txt") {
		t.Errorf("with an assume-unchanged file: found %q, git finds %q", got, want)
	}
}

func TestSearchOfManyCandidatesLeavesThemToGit(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	listed := model.ProjectFiles{}
	for index := range maxSearchPathspecBytes / 20 {
		listed.Files = append(listed.Files, fmt.Sprintf("%s/missing-%d.txt", root, index))
	}
	if pathspecs, narrowed := searchPathspecs(rawTextDisk{osvfs.FS()}, root, tokenPattern, listed); narrowed {
		t.Errorf("%d pathspecs", len(pathspecs))
	}
}
