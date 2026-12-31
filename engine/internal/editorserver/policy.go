package editorserver

// The checkers a folder's loadwise config selects, with the files that selection depends on, and the stamp that tells
// whether the other languages' inputs changed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const maxPolicyBytes = 256 * 1024

// policyFiles lists what the root config inherits from, inside the project, including a deleted parent, so that
// restoring it triggers another scan.
func policyFiles(ctx context.Context, root, filename string) []string {
	boundary, err := observed.Realpath(root)
	if err != nil {
		return nil
	}
	for directory := boundary; ; directory = filepath.Dir(directory) {
		if _, err := observed.Lstat(filepath.Join(directory, ".git")); err == nil {
			boundary = directory
			break
		}
		if filepath.Dir(directory) == directory {
			break
		}
	}
	var files []string
	seen := map[string]bool{}
	for ctx.Err() == nil && len(seen) < 32 {
		extends := inheritedPath(filename)
		if extends == "" {
			break
		}
		requested, _ := insideRoot(filepath.Dir(filename), filepath.FromSlash(extends), true)
		directory, err := observed.Realpath(filepath.Dir(requested))
		identity, identityErr := observed.Realpath(requested)
		if identityErr == nil && !insideOrEqual(boundary, identity) {
			break
		}
		if err == nil && insideOrEqual(boundary, directory) {
			files = appendNew(files, requested)
		}
		if identityErr != nil || seen[fileKey(identity)] {
			break
		}
		seen[fileKey(identity)] = true
		files = appendNew(files, identity)
		filename = requested
	}
	return files
}

// inheritedPath is the "extends" of a readable, small config, "" otherwise. LoadConfig reports what is wrong with it.
func inheritedPath(filename string) string {
	info, err := observed.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPolicyBytes {
		return ""
	}
	contents, err := observed.ReadFile(filename)
	if err != nil {
		return ""
	}
	text := strings.TrimPrefix(string(contents), byteOrderMark)
	if strings.HasSuffix(strings.ToLower(filename), ".jsonc") {
		if text, err = template.MaskJsonComments(filename, text); err != nil {
			return ""
		}
	}
	var config struct {
		Extends string `json:"extends"`
	}
	if json.Unmarshal([]byte(text), &config) != nil {
		return ""
	}
	return config.Extends
}

// readProjectCheckers is the "checkers" of the folder's config, nil when it selects none.
func readProjectCheckers(ctx context.Context, root string, onFiles func([]string)) ([]string, error) {
	var files []string
	defer func() {
		if ctx.Err() == nil && onFiles != nil {
			onFiles(files)
		}
	}()
	for _, name := range loadwiseConfigNames {
		filename := filepath.Join(root, name)
		info, err := observed.Stat(filename)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Size() > maxPolicyBytes {
			return nil, errors.New("The editor policy " + filename + " exceeds the limit of " + strconv.Itoa(maxPolicyBytes/1024) + " KiB.")
		}
		files = policyFiles(ctx, root, filename)
		loaded, err := lwconfig.LoadConfig(root, &filename, root, func(name string) string {
			if name == "LOADWISE_EDITOR_SCAN" {
				return "1"
			}
			return os.Getenv(name)
		})
		if err != nil || loaded == nil {
			return nil, err
		}
		value, present := loaded.Config.Get("checkers")
		items, isList := value.([]any)
		if !present || !isList {
			return nil, ctx.Err()
		}
		checkers := []string{}
		for _, item := range items {
			if checker, ok := item.(string); ok {
				checkers = append(checkers, checker)
			}
		}
		return checkers, ctx.Err()
	}
	return nil, ctx.Err()
}

const (
	maxDirectories     = 2048
	maxEntries         = 25000
	maxSourceBytes     = 1024 * 1024
	maxTotalBytes      = 8 * 1024 * 1024
	selectionTimeoutMs = 600
)

var (
	polyglotFiles    = regexp.MustCompile(`(?i)\.(?:py|go|java|cs|rs|rb|php|kt|kts)$`)
	excludedFolders  = strings.Fields(".git node_modules dist build coverage .next .nuxt .venv venv __pycache__ .cache .turbo target vendor .worktrees")
	errUnverifiable  = errors.New("Unverifiable polyglot input")
	ignoreFileNames  = []string{".gitignore", ".ignore"}
	gitOutputMaximum = 8192
)

type selectionStamp struct{ content, generation string }

// A variable, so that a test on a loaded machine can give Git longer than the editor does.
var selectionGitTimeoutMs = selectionTimeoutMs

func gitSelectionFiles(root, repository string) ([]string, error) {
	timeout := selectionGitTimeoutMs
	options := system.GitRunOptions{TimeoutMs: &timeout, MaxBuffer: &gitOutputMaximum}
	common := system.RunGit(root, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, options)
	if !common.OK {
		return nil, errUnverifiable
	}
	commonDir := strings.TrimRight(common.Stdout, "\r\n")
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	files := []string{filepath.Join(commonDir, "info", "exclude"), filepath.Join(commonDir, "config"),
		filepath.Join(home, ".gitconfig"), filepath.Join(xdg, "git", "config")}
	configured := system.RunGit(root, []string{"config", "--null", "--path", "--get", "core.excludesFile"}, options)
	if !configured.OK {
		if configured.Status == nil || *configured.Status != 1 {
			return nil, errUnverifiable
		}
		return append(files, filepath.Join(xdg, "git", "ignore")), nil
	}
	if filename := strings.TrimSuffix(configured.Stdout, "\x00"); filename != "" {
		first, _ := insideRoot(root, filename, true)
		second, _ := insideRoot(repository, filename, true)
		files = append(files, first, second)
	}
	return files, nil
}

func statIdentity(info os.FileInfo) string {
	return strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + ":" + info.Mode().String()
}

// selectionFile is a regular file's bytes and identity; missing is not an error.
func selectionFile(filename string, maximum int, budget *int) (contents []byte, generation string, found bool, err error) {
	link, err := observed.Lstat(filename)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", false, nil
	}
	if err != nil || !link.Mode().IsRegular() {
		return nil, "", false, errUnverifiable
	}
	file, err := observed.OpenNonBlocking(filename)
	if err != nil {
		return nil, "", false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || statIdentity(info) != statIdentity(link) || !os.SameFile(info, link) || info.Size() > int64(min(maximum, *budget)) {
		return nil, "", false, errUnverifiable
	}
	*budget -= int(info.Size())
	contents, err = io.ReadAll(io.LimitReader(file, info.Size()+1))
	after, statErr := file.Stat()
	if err != nil || statErr != nil || int64(len(contents)) != info.Size() || statIdentity(after) != statIdentity(info) {
		return nil, "", false, errUnverifiable
	}
	return contents, statIdentity(info), true, nil
}

func parentSelectionFiles(root string) ([]string, error) {
	var files []string
	for _, name := range loadwiseConfigNames {
		files = append(files, filepath.Join(root, name))
	}
	repository := ""
	for directory := root; ; directory = filepath.Dir(directory) {
		for _, name := range ignoreFileNames {
			files = append(files, filepath.Join(directory, name))
		}
		if repository == "" {
			_, err := observed.Lstat(filepath.Join(directory, ".git"))
			if err == nil {
				repository = directory
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		if filepath.Dir(directory) == directory {
			break
		}
	}
	if repository == "" {
		return files, nil
	}
	git, err := gitSelectionFiles(root, repository)
	return append(files, git...), err
}

// polyglotSelectionStamp says nothing (false) whenever the inputs cannot be checked; the regular scan then stands.
func polyglotSelectionStamp(ctx context.Context, root string) (selectionStamp, bool) {
	none := selectionStamp{}
	policy, err := parentSelectionFiles(root)
	if err != nil {
		return none, false
	}
	isPolicy := map[string]bool{}
	for _, filename := range policy {
		isPolicy[filename] = true
	}
	pending := []string{root}
	var sources, directories []string
	identities := map[string]string{}
	entries := 0
	for index := 0; index < len(pending); index++ {
		directory := pending[index]
		if ctx.Err() != nil || len(pending) > maxDirectories {
			return none, false
		}
		directories = append(directories, directory)
		if info, err := observed.Lstat(directory); err == nil {
			identities[directory] = statIdentity(info)
		}
		listed, err := observed.ReadDir(directory)
		if err != nil {
			return none, false
		}
		for _, entry := range listed {
			if entries++; ctx.Err() != nil || entries > maxEntries {
				return none, false
			}
			filename := filepath.Join(directory, entry.Name())
			lower := strings.ToLower(entry.Name())
			if slices.Contains(ignoreFileNames, lower) && !isPolicy[filename] {
				isPolicy[filename] = true
				policy = append(policy, filename)
			}
			if lower == ".git" && directory != root {
				return none, false
			}
			if slices.Contains(excludedFolders, entry.Name()) {
				continue
			}
			if entry.IsDir() {
				pending = append(pending, filename)
			} else if entry.Type().IsRegular() && polyglotFiles.MatchString(entry.Name()) {
				sources = append(sources, filename)
			}
		}
	}
	content, generation := sha256.New(), sha256.New()
	budget := maxTotalBytes
	all := append(slices.Clone(sources), policy...)
	slices.SortFunc(all, jskit.CompareStrings)
	for _, filename := range slices.Compact(all) {
		if ctx.Err() != nil {
			return none, false
		}
		maximum := maxSourceBytes
		if isPolicy[filename] {
			maximum = maxPolicyBytes
		}
		bytes, identity, found, err := selectionFile(filename, maximum, &budget)
		if err != nil {
			return none, false
		}
		length := "-"
		if found {
			length = strconv.Itoa(len(bytes))
		}
		content.Write([]byte(filename + "\x00" + length + "\x00"))
		content.Write(bytes)
		generation.Write([]byte(filename + "\x00" + identity + "\x00"))
	}
	slices.Sort(directories)
	for _, directory := range directories {
		current := ""
		if info, err := observed.Lstat(directory); err == nil {
			current = statIdentity(info)
		}
		if ctx.Err() != nil || current != identities[directory] {
			return none, false
		}
		generation.Write([]byte(directory + "\x00" + current + "\x00"))
	}
	return selectionStamp{hex.EncodeToString(content.Sum(nil)), hex.EncodeToString(generation.Sum(nil))}, true
}
