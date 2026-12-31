package editorserver

// File URIs, and whether a path stays inside a workspace folder. Reads only need the lexical check; anything the
// server writes, or asks the editor to write, also resolves symbolic links.

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const onWindows = runtime.GOOS == "windows"

func fileKey(filename string) string { return system.FileKey(filename) }

func insideOrEqual(parent, child string) bool { return system.IsPathInsideOrEqual(parent, child) }

func inside(parent, child string) bool {
	return insideOrEqual(parent, child) && !insideOrEqual(child, parent)
}

func toPosix(filename string) string {
	if onWindows {
		return strings.ReplaceAll(filename, "\\", "/")
	}
	return filename
}

func relativePosix(root, filename string) string {
	relative, err := filepath.Rel(root, filename)
	if err != nil {
		return toPosix(filename)
	}
	if relative == "." {
		return ""
	}
	return toPosix(relative)
}

// filenameOf is url.fileURLToPath for a file: URI, false for anything it refuses.
func filenameOf(uri string) (string, bool) {
	if len(uri) < 5 || !strings.EqualFold(uri[:5], "file:") {
		return "", false
	}
	rest := uri[5:]
	if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
		rest = rest[:cut]
	}
	if onWindows {
		rest = strings.ReplaceAll(rest, "\\", "/")
	}
	host := ""
	if strings.HasPrefix(rest, "//") {
		var found bool
		host, rest, found = strings.Cut(rest[2:], "/")
		rest = "/" + rest
		if !found && host == "" {
			return "", false
		}
		if strings.EqualFold(host, "localhost") {
			host = ""
		}
	} else if !strings.HasPrefix(rest, "/") {
		rest = "/" + rest
	}
	lower := strings.ToLower(rest)
	if strings.Contains(lower, "%2f") || onWindows && strings.Contains(lower, "%5c") {
		return "", false
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil {
		return "", false
	}
	if !onWindows {
		if host != "" {
			return "", false
		}
		return filepath.Clean(decoded), true
	}
	if host != "" {
		return filepath.Clean("\\\\" + strings.ToLower(host) + filepath.FromSlash(decoded)), true
	}
	if len(decoded) < 3 || decoded[2] != ':' || !isLetter(decoded[1]) {
		return "", false
	}
	return filepath.Clean(filepath.FromSlash(decoded[1:])), true
}

func isLetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// fileURI is url.pathToFileURL(filename).href.
func fileURI(filename string) string {
	const escaped = " \"#%<>?[]^`{|}~"
	const digits = "0123456789ABCDEF"
	path := filename
	if onWindows {
		path = strings.ReplaceAll(path, "\\", "/")
	}
	var output strings.Builder
	output.WriteString("file://")
	if onWindows && strings.HasPrefix(path, "//") {
		path = path[2:]
	} else if !strings.HasPrefix(path, "/") {
		output.WriteByte('/')
	}
	for index := 0; index < len(path); index++ {
		character := path[index]
		if character > 0x20 && character < 0x7f && !strings.ContainsRune(escaped, rune(character)) &&
			(onWindows || character != '\\') {
			output.WriteByte(character)
			continue
		}
		output.Write([]byte{'%', digits[character>>4], digits[character&15]})
	}
	return output.String()
}

// pathResolver returns the verified path of a filename that stays inside root, "" otherwise.
func pathResolver(root string) func(string) string {
	realRoot := ""
	return func(filename string) string {
		if !insideOrEqual(root, filename) {
			return ""
		}
		if realRoot == "" {
			resolved, err := fixwrite.RealTarget(root)
			if err != nil {
				return ""
			}
			realRoot = resolved
		}
		// A link loop or an unreadable folder cannot be shown to stay inside.
		target, err := fixwrite.RealTarget(filename)
		if err != nil || !insideOrEqual(realRoot, target) {
			return ""
		}
		return target
	}
}

func resolvedPathInside(root, filename string) string { return pathResolver(root)(filename) }

// realPathChecker resolves the folder and each file once, which matters when a report carries thousands of fixes.
func realPathChecker(root string) func(string) bool {
	resolve := pathResolver(root)
	checked := map[string]bool{}
	return func(filename string) bool {
		answer, known := checked[filename]
		if !known {
			answer = resolve(filename) != ""
			checked[filename] = answer
		}
		return answer
	}
}

func isRealPathInside(root, filename string) bool { return resolvedPathInside(root, filename) != "" }

func hasSeparatelyListedComponent(left, right string) (bool, error) {
	listed := func(directory, name string) (bool, error) {
		entries, err := observed.ReadDir(directory)
		for _, entry := range entries {
			if entry.Name() == name {
				return true, nil
			}
		}
		return false, err
	}
	for left != right {
		leftParent, rightParent := filepath.Dir(left), filepath.Dir(right)
		leftName, rightName := filepath.Base(left), filepath.Base(right)
		if leftName != rightName {
			first, err := listed(leftParent, leftName)
			if err != nil {
				return false, err
			}
			second, err := listed(rightParent, rightName)
			if err != nil {
				return false, err
			}
			if first && second {
				return true, nil
			}
		}
		if leftParent == left || rightParent == right {
			return false, nil
		}
		left, right = leftParent, rightParent
	}
	return false, nil
}

// samePathSpelling compares alternate case spellings only when both names refer to the same native file.
func samePathSpelling(left, right string) bool {
	if left == right {
		return true
	}
	if !strings.EqualFold(left, right) {
		return false
	}
	// A component spelled two ways and listed under each spelling is a separate entry, not one folded name.
	separate, err := hasSeparatelyListedComponent(left, right)
	if err != nil || separate {
		return false
	}
	first, err := observed.Stat(left)
	if err != nil {
		return false
	}
	second, err := observed.Stat(right)
	return err == nil && os.SameFile(first, second)
}

// insideRoot resolves file against root; false when it escapes, or is root itself unless allowRoot.
func insideRoot(root, file string, allowRoot bool) (string, bool) {
	filename := file
	if !filepath.IsAbs(filename) {
		// A rooted path without a drive takes the folder's volume, as path.resolve gives it.
		if onWindows && (strings.HasPrefix(file, "/") || strings.HasPrefix(file, "\\")) {
			filename = filepath.VolumeName(root) + file
		} else {
			filename = filepath.Join(root, file)
		}
	}
	filename = filepath.Clean(filename)
	if allowRoot {
		return filename, insideOrEqual(root, filename)
	}
	return filename, inside(root, filename)
}
