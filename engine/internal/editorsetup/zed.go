package editorsetup

// Zed setup: installs the extension and registers the server in Zed's settings.

import (
	"errors"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	zedExtensionID = "loadwise"
	autoUpdateKey  = "auto_update_extensions"
)

var (
	// The manifest goes last so Zed never indexes a manifest without its module.
	packagedFiles    = []string{"LICENSE", "extension.wasm", "extension.toml"}
	developmentFiles = []string{"extension.toml", "Cargo.toml", "Cargo.lock", "LICENSE", "src/lib.rs"}
)

// zedDataDirectory matches `paths::data_dir` in the Zed source.
func zedDataDirectory() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(firstNonEmpty(absoluteSetting("LOCALAPPDATA"), filepath.Join(homeDirectory(), "AppData", "Local")), "Zed")
	case "darwin":
		return filepath.Join(homeDirectory(), "Library", "Application Support", "Zed")
	}
	return filepath.Join(firstNonEmpty(absoluteSetting("FLATPAK_XDG_DATA_HOME"), absoluteSetting("XDG_DATA_HOME"),
		filepath.Join(homeDirectory(), ".local", "share")), "zed")
}

// zedSettingsFile matches `paths::settings_file` in the Zed source.
func zedSettingsFile() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(firstNonEmpty(absoluteSetting("APPDATA"), filepath.Join(homeDirectory(), "AppData", "Roaming")),
			"Zed", "settings.json")
	case "darwin":
		return filepath.Join(homeDirectory(), ".config", "zed", "settings.json")
	}
	return filepath.Join(firstNonEmpty(absoluteSetting("FLATPAK_XDG_CONFIG_HOME"), absoluteSetting("XDG_CONFIG_HOME"),
		filepath.Join(homeDirectory(), ".config")), "zed", "settings.json")
}

func isSettingSpace(character rune) bool { return unicode.IsSpace(character) || character == '\uFEFF' }

func skipWhitespace(text string, index int) int {
	for index < len(text) {
		character, size := utf8.DecodeRuneInString(text[index:])
		if !isSettingSpace(character) {
			break
		}
		index += size
	}
	return index
}

func stringEnd(text string, start int) int {
	index := start + 1
	for index < len(text) && text[index] != '"' {
		if text[index] == '\\' {
			index++
		}
		index++
	}
	return min(index+1, len(text))
}

// namedValueOffset is where the value starts when the string at text[start:end] is the member name key.
func namedValueOffset(text string, start, end int, key string) (int, bool) {
	colon := skipWhitespace(text, end)
	if colon >= len(text) || text[colon] != ':' {
		return 0, false
	}
	if name, err := jsv.Parse(text[start:end]); err != nil || name != key {
		return 0, false
	}
	return skipWhitespace(text, colon+1), true
}

// memberValueOffset is the offset of the value of a direct member of the object that opens at objectStart, in
// comment-masked JSONC. Like JSON.parse, a repeated key resolves to its last occurrence.
func memberValueOffset(text string, objectStart int, key string) (int, bool) {
	depth, found, located := 0, 0, false
	for index := objectStart + 1; index < len(text); {
		character := text[index]
		if character == '"' {
			start := index
			index = stringEnd(text, start)
			if depth != 0 {
				continue
			}
			if offset, matched := namedValueOffset(text, start, index, key); matched {
				found, located = offset, true
			}
			continue
		}
		if character == '{' || character == '[' {
			depth++
		}
		if character == '}' || character == ']' {
			if depth == 0 {
				return found, located
			}
			depth--
		}
		index++
	}
	return 0, false
}

// insertMember inserts member as the first member of the object that opens at objectStart.
func insertMember(source, masked string, objectStart int, member, indent string) string {
	next := skipWhitespace(masked, objectStart+1)
	empty := next < len(masked) && masked[next] == '}'
	// Follow the object's layout: one member per line, or members on the opening line.
	multiline := strings.ContainsAny(masked[objectStart+1:next], "\r\n")
	inserted := " "
	if multiline {
		// A CRLF file keeps CRLF, so the edit does not leave mixed line endings.
		inserted = lineEndingOf(source) + indent
	}
	inserted += member
	if !empty {
		inserted += ","
	} else if !multiline {
		inserted += " "
	}
	return source[:objectStart+1] + inserted + source[objectStart+1:]
}

var trailingCommasAndStrings = lazyregexp.MustCompile(`"(?:\\(?s:.)|[^"\\])*"|,[\s\p{Z}]*[}\]]`)

func parseSettings(source string) (string, jsv.Value, error) {
	masked, err := maskComments(source)
	if err != nil {
		return "", nil, err
	}
	// Zed accepts trailing commas; blank them with the same width so offsets still match the source.
	strict := trailingCommasAndStrings.ReplaceAllStringFunc(masked, func(token string) string {
		if strings.HasPrefix(token, ",") {
			return " " + token[1:]
		}
		return token
	})
	settings, err := jsv.Parse(strict)
	return masked, settings, err
}

type autoUpdate struct {
	status, reason string
}

// disableZedAutoUpdate exempts an npm-installed extension from Zed's registry auto-update, so a registry extension that
// reuses its id can never replace it. It edits the JSONC text in place to keep the user's comments and formatting.
func disableZedAutoUpdate(file, extension string) (autoUpdate, error) {
	written := autoUpdate{status: "written"}
	manual := func(reason string) (autoUpdate, error) { return autoUpdate{status: "manual", reason: reason}, nil }
	content, err := observed.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return written, err
	}
	source := string(content)
	if strings.TrimFunc(source, isSettingSpace) == "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
			return written, err
		}
		settings := object(autoUpdateKey, object(extension, false))
		return written, fixwrite.WriteFileAtomic(file, jsv.MustStringify(settings, 2)+"\n", nil)
	}
	masked, settings, err := parseSettings(source)
	if err != nil {
		return manual("its JSON could not be parsed")
	}
	root, ok := settings.(*jsv.Object)
	if !ok {
		return manual("it does not contain a settings object")
	}
	existing := root.Object(autoUpdateKey)
	if existing != nil && existing.Get(extension) == false {
		return autoUpdate{status: "unchanged"}, nil
	}
	if root.Has(autoUpdateKey) && existing == nil {
		return manual(`its "` + autoUpdateKey + `" value is not an object`)
	}
	if existing != nil && existing.Has(extension) {
		return manual(`it already sets "` + extension + `" in "` + autoUpdateKey + `"`)
	}
	rootStart := skipWhitespace(masked, 0)
	if existing == nil {
		return written, fixwrite.WriteFileAtomic(file,
			insertMember(source, masked, rootStart, `"`+autoUpdateKey+`": { "`+extension+`": false }`, "  "), nil)
	}
	objectStart, located := memberValueOffset(masked, rootStart, autoUpdateKey)
	if !located || objectStart >= len(masked) || masked[objectStart] != '{' {
		return manual(`its "` + autoUpdateKey + `" object could not be located`)
	}
	return written, fixwrite.WriteFileAtomic(file, insertMember(source, masked, objectStart, `"`+extension+`": false`, "    "), nil)
}

func autoUpdateSettingLine(extension string) string {
	return `"` + autoUpdateKey + `": { "` + extension + `": false }`
}

func copyFileAtomic(source, target string) error {
	temporary := fixwrite.TemporarySibling(target)
	defer func() { _ = os.Remove(temporary) }()
	if err := copyExclusive(source, temporary); err != nil {
		return err
	}
	return fixwrite.RenameWithRetry(temporary, target, nil)
}

// registerServer records the user-level server in the extension's work directory. The extension reads it at launch, so
// a Loadwise upgrade only rewrites this file and never rebuilds the extension.
func registerServer(zedDirectory string, server serverCommand) error {
	work := filepath.Join(zedDirectory, "extensions", "work", zedExtensionID)
	if err := os.MkdirAll(work, 0o777); err != nil {
		return err
	}
	args := []any{}
	for _, argument := range server.args() {
		args = append(args, argument)
	}
	return writeAtomic(filepath.Join(work, "server.json"),
		jsv.MustStringify(object("command", server.command, "args", args), 2))
}

// installPackagedExtension copies the prebuilt extension where Zed keeps extensions installed from its registry.
func installPackagedExtension(zedDirectory, packaged string) (string, error) {
	installed := filepath.Join(zedDirectory, "extensions", "installed")
	target := filepath.Join(installed, zedExtensionID)
	// A development install is a link to its source folder; replace the link, never the folder it points to.
	if isLink(target) {
		if err := os.Remove(target); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(target, 0o777); err != nil {
		return "", err
	}
	for _, file := range packagedFiles {
		if err := copyFileAtomic(filepath.Join(packaged, file), filepath.Join(target, file)); err != nil {
			return "", err
		}
	}
	// Zed rebuilds its extension index at startup when the installed folder is newer than the index.
	now := time.Now()
	return target, os.Chtimes(installed, now, now)
}

func prepareDevelopmentExtension(packaged, directory string) error {
	if err := os.MkdirAll(filepath.Join(directory, "src"), 0o777); err != nil {
		return err
	}
	for _, file := range developmentFiles {
		content, err := observed.ReadFile(filepath.Join(packaged, filepath.FromSlash(file)))
		if err != nil {
			return err
		}
		if err := writeAtomic(filepath.Join(directory, filepath.FromSlash(file)), string(content)); err != nil {
			return err
		}
	}
	return nil
}

type zedPaths struct {
	// zed is Zed's data directory, packaged the integrations/zed folder of the Loadwise package, development where the
	// development extension is written when the package has no prebuilt module, settings Zed's user settings file.
	zed, packaged, development, settings string
}

func setupZed(paths zedPaths, server serverCommand) (string, error) {
	if err := registerServer(paths.zed, server); err != nil {
		return "", err
	}
	launch := "Loadwise server: " + strings.Join(server.argv(), " ")
	if !isFile(filepath.Join(paths.packaged, "extension.wasm")) {
		// Source checkouts have no prebuilt module until `npm run build:zed`; contributors build it in Zed instead.
		return strings.Join([]string{
			"This Loadwise build has no prebuilt Zed extension. In Zed run “zed: install dev extension” and select:",
			paths.development,
			"Zed compiles the extension using Rust installed via rustup.",
			launch,
		}, "\n"), prepareDevelopmentExtension(paths.packaged, paths.development)
	}
	// Opt out before installing: Zed would otherwise replace this copy with any registry extension using the same id.
	update, err := disableZedAutoUpdate(paths.settings, zedExtensionID)
	if err != nil {
		return "", err
	}
	installed, err := installPackagedExtension(paths.zed, paths.packaged)
	if err != nil {
		return "", err
	}
	note := "Zed registry auto-updates are off for this extension in " + paths.settings + "."
	if update.status == "manual" {
		note = "Warning: " + paths.settings + " was left unchanged because " + update.reason +
			". Add this setting so Zed never replaces the extension from its registry:\n" + autoUpdateSettingLine(zedExtensionID)
	}
	return strings.Join([]string{"Installed the Loadwise Zed extension in " + installed + ".", note, launch,
		"Restart Zed, then open a supported file in a trusted project folder."}, "\n"), nil
}
