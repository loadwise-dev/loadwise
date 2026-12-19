package sharedmisc

import (
	"bytes"
	"encoding/json"
	"os"
	pathpkg "path"
	"strings"
	"unicode"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// normalizeSlashes is normalizeSlashes of lib/shared/system/posix-path.ts.
func normalizeSlashes(text string) string {
	return system.NormalizeSlashes(text)
}

// parentDirectory is path.dirname for a slash-separated absolute path; a root is its own parent.
func parentDirectory(directory string) string {
	index := strings.LastIndexByte(directory, '/')
	switch {
	case index < 0:
		return directory
	case index == 0:
		return "/"
	case strings.HasSuffix(directory[:index], ":"):
		return directory[:index+1]
	}
	return directory[:index]
}

// baseName is path.basename.
func baseName(file string) string {
	return file[strings.LastIndexByte(file, '/')+1:]
}

// posixBaseName is path.posix.basename: trailing slashes do not count.
func posixBaseName(file string) string {
	return baseName(strings.TrimRight(file, "/"))
}

// joinPath is path.join(directory, name) for a plain entry name.
func joinPath(directory string, name string) string {
	if strings.HasSuffix(directory, "/") {
		return directory + name
	}
	return directory + "/" + name
}

// isAbsolutePath is path.isAbsolute for slash-separated paths, with a Windows drive letter or without.
func isAbsolutePath(file string) bool {
	file = normalizeSlashes(file)
	if strings.HasPrefix(file, "/") {
		return true
	}
	return len(file) >= 3 && file[1] == ':' && file[2] == '/' && unicode.IsLetter(rune(file[0]))
}

// currentDirectoryOf is process.cwd() of the scan a file system of the engine belongs to; "" (the working directory of
// this process) for any other file system, such as the in-memory ones of a test.
func currentDirectoryOf(fileSystem vfs.FS) (directory string) {
	defer func() {
		if recover() != nil {
			directory = ""
		}
	}()
	return rule.ScanOf(fileSystem).CurrentDirectory
}

// workingDirectory is process.cwd() with forward slashes.
func workingDirectory() string {
	directory, _ := os.Getwd()
	return normalizeSlashes(directory)
}

// resolvePath is path.resolve(base, entry); a relative base resolves against the working directory.
func resolvePath(base string, entry string) string {
	entry = normalizeSlashes(entry)
	if isAbsolutePath(entry) {
		return pathpkg.Clean(entry)
	}
	if base == "" {
		base = workingDirectory()
	} else if !isAbsolutePath(base) {
		base = resolvePath("", base)
	}
	return pathpkg.Clean(joinPath(normalizeSlashes(base), entry))
}

// isOutsideRelative is `relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)`, the
// test a relative path outside its base fails.
func isOutsideRelative(relative string) bool {
	return relative == ".." || strings.HasPrefix(relative, "../") || isAbsolutePath(relative)
}

// declaredWorkspaceDirectories is declaredWorkspaceDirectories of lib/shared/workspaces.ts, with the `try/catch` of its
// caller: a throw (a panic here) means no declared workspaces.
func declaredWorkspaceDirectories(fileSystem vfs.FS, root string) (directories []string, thrown bool) {
	defer func() {
		if recover() != nil {
			directories, thrown = nil, true
		}
	}()
	return sharedcore.DeclaredWorkspaceDirectories(fileSystem, root, nil), false
}

// manifestObject is the top-level object of a JSON text; ok is false for any other value or a syntax error.
func manifestObject(text string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &fields) != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// jsonObjectEntries is Object.entries(value) for a JSON object, in the order JavaScript lists it: first insertion
// position, last value. Anything that is not an object has no entries.
func jsonObjectEntries(raw json.RawMessage) *jskit.Map[string, json.RawMessage] {
	entries := jskit.NewMap[string, json.RawMessage]()
	if len(raw) == 0 {
		return entries
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return entries
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, isKey := keyToken.(string)
		if err != nil || !isKey {
			return entries
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return entries
		}
		entries.Set(key, value)
	}
	return entries
}

// jsonString is the value of a JSON string; ok is false for any other value.
func jsonString(raw json.RawMessage) (string, bool) {
	var text string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &text) != nil {
		return "", false
	}
	return text, true
}

type jsonRaw = json.RawMessage

// binEntries is the string entries of `bin`: a path, or the values of an object or array of paths.
func binEntries(raw jsonRaw) []string {
	if single, isText := jsonString(raw); isText {
		return []string{single}
	}
	var entries []string
	if len(raw) > 0 && raw[0] == '[' {
		var items []jsonRaw
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
		for _, item := range items {
			if entry, isText := jsonString(item); isText {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	jsonObjectEntries(raw).Each(func(_ string, value jsonRaw) {
		if entry, isText := jsonString(value); isText {
			entries = append(entries, entry)
		}
	})
	return entries
}
