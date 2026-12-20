// Port of lib/security/sample-credential-path.ts.
//
// Where a credential sits decides whether its format alone confirms it: a token or key under an example, demo,
// sample, test or fixture path is usually a documented or revoked value, so it is reported but not confirmed. Both
// secret scanners judge the same path, taken from the repository root, so a project kept in a folder named like a
// demo is judged by the paths inside it only when it is its own repository.
package coreproject

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A whole name segment between ".", "-" or "_" separators, so "resample.ts" and "sampleService.ts" do not count but
// "user.example.ts", "docker-examples" and "__tests__" do.
var sampleWord = jsre.MustCompile(`^(?:examples?|samples?|demos?|fixtures?|tests?|specs?|mocks?)$`, "i")
var nameSeparators = jsre.MustCompile(`[._-]+`, "")
var pathSeparators = jsre.MustCompile(`[\\/]`, "")

// RepositoryRootCache holds repository roots already found, by folder; each scan keeps its own, so a later `git
// init` is seen. A nil pointer value stands for an undefined result; a missing key for a folder not seen yet.
type RepositoryRootCache = map[string]*string

func hasSampleSegment(name string) bool {
	return slices.ContainsFunc(nameSeparators.Split(name), sampleWord.Test)
}

// IsSampleCredentialPath is isSampleCredentialPath: true for a repository-relative path under an example, demo,
// sample, test or fixture folder, or named like one.
func IsSampleCredentialPath(relativePath string) bool {
	return slices.ContainsFunc(pathSeparators.Split(relativePath), hasSampleSegment)
}

// RepositoryRoot is repositoryRoot: the nearest folder at or above `folder` that holds `.git`, nil outside a
// repository. A nil cache stands for the default `new Map()`.
func RepositoryRoot(fileSystem vfs.FS, folder string, cache RepositoryRootCache) *string {
	if cache == nil {
		cache = RepositoryRootCache{}
	}
	if root, cached := cache[folder]; cached {
		return root
	}
	parent := tspath.GetDirectoryPath(folder)
	var root *string
	gitEntry := tspath.CombinePaths(folder, ".git")
	if fileSystem.FileExists(gitEntry) || fileSystem.DirectoryExists(gitEntry) {
		root = &folder
	} else if parent != folder {
		root = RepositoryRoot(fileSystem, parent, cache)
	}
	cache[folder] = root
	return root
}

// RepositoryRelativePath is repositoryRelativePath: the file's path from its repository root, or from the scan root
// outside a repository. A file outside both keeps only its name. The TS default scanRoot is process.cwd(); callers
// pass it (context.Scan.CurrentDirectory). A nil cache stands for the default `new Map()`.
func RepositoryRelativePath(fileSystem vfs.FS, absoluteFile string, scanRoot string, cache RepositoryRootCache) string {
	file := tspath.GetNormalizedAbsolutePath(absoluteFile, scanRoot)
	root := tspath.GetNormalizedAbsolutePath(scanRoot, scanRoot)
	if repository := RepositoryRoot(fileSystem, tspath.GetDirectoryPath(file), cache); repository != nil {
		root = *repository
	}
	relative, inside := relativeInside(root, file, fileSystem.UseCaseSensitiveFileNames())
	if !inside || relative == "" || strings.HasPrefix(relative, "..") {
		return tspath.GetBaseFileName(file)
	}
	return relative
}

// relativeInside is path.relative(root, file) for a file below root: a file anywhere else gets a `..` path or, across
// drives, an absolute one, and the caller keeps only its name then.
func relativeInside(root string, file string, caseSensitive bool) (relative string, inside bool) {
	prefix := tspath.EnsureTrailingDirectorySeparator(root)
	if len(file) < len(prefix) {
		return "", false
	}
	head := file[:len(prefix)]
	if head != prefix && (caseSensitive || !strings.EqualFold(head, prefix)) {
		return "", false
	}
	return file[len(prefix):], true
}
