package sharedmisc

import (
	"encoding/json"
	"io/fs"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// DistributionSibling recognizes paired source and dist-<source> directories.
// Derive the sibling from the scanned path, never from arbitrary config values.
// Callers still need matching contents or a source map to prove a copy.
func DistributionSibling(files vfs.FS, root, file string) string {
	if !strings.Contains(file, "dist-") || files == nil || root == "" {
		return ""
	}
	root = strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/")
	relative := strings.TrimPrefix(file, root+"/")
	if !fs.ValidPath(relative) || strings.ContainsAny(relative, "\\:") {
		return ""
	}
	before, tail, found := strings.Cut("/"+relative, "/dist-")
	folder, rest, hasFile := strings.Cut(tail, "/")
	if !found || !hasFile || !fs.ValidPath(folder) || folder == "." {
		return ""
	}
	base := root + before + "/"
	configText := ReadDistributionMetadata(files, base+"tsconfig.json")
	var config struct {
		CompilerOptions struct{ OutDir string }
	}
	if configText == "" || json.Unmarshal([]byte(configText), &config) != nil ||
		strings.TrimPrefix(config.CompilerOptions.OutDir, "./") != "dist-"+folder {
		return ""
	}
	return base + folder + "/" + rest
}

// ReadDistributionMetadata limits provenance checks to small, regular files.
func ReadDistributionMetadata(files vfs.FS, name string) string {
	const maxBytes = 64 * 1024
	if info := files.Stat(name); info == nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return ""
	}
	if strings.ReplaceAll(files.Realpath(name), "\\", "/") != name {
		return ""
	}
	text, _ := files.ReadFile(name)
	return text
}

func IsDistributionCopy(files vfs.FS, root, file, text string) bool {
	sibling := DistributionSibling(files, root, file)
	return sibling != "" && text != "" && ReadDistributionMetadata(files, sibling) == text
}
