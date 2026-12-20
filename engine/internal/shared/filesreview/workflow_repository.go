// Port of lib/security/files/workflow-repository.ts.
package filesreview

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreproject"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// Facts about the repository a GitHub Actions file belongs to: whether GitHub runs the workflow at all, which
// action refs a `gh actions-lock` file pins to a commit, and who owns the repository on github.com. Each scan builds
// its own facts, so a lock file or remote changed between scans in one process is read again.

// WorkflowRepository is the hoisted type of model: what the GitHub Actions checks know about the file's repository.
type WorkflowRepository = model.WorkflowRepository

// WorkflowRepositories is the WorkflowRepositories interface: repository facts for one scan.
type WorkflowRepositories struct {
	// RelativePath is relativePath: the file's path from its repository root, or from `scanRoot` outside a repository
	// (the TS default is process.cwd(): callers pass the scan's CurrentDirectory).
	RelativePath func(absoluteFile string, scanRoot string) string
	Workflow     func(absoluteFile string) WorkflowRepository
}

var rootWorkflowPath = jsre.MustCompile(`^\.github\/workflows\/[^/]+\.ya?ml$`, "i")
var workflowPath = jsre.MustCompile(`(?:^|\/)\.github\/workflows\/[^/]+\.ya?ml$`, "i")

const lockFile = ".github/workflows/actions.lock"

// Git object ids are SHA-1 or SHA-256, written with their algorithm.
var lockedCommit = jsre.MustCompile(`^(?:sha1-[0-9a-f]{40}|sha256-[0-9a-f]{64})$`, "")
var lockedAction = jsre.MustCompile(`^[\w.-]+\/[\w./-]+@([^@\s]+)$`, "")
var originSection = jsre.MustCompile(`^\s*\[remote\s+"origin"\]\s*$`, "")
var sectionStart = jsre.MustCompile(`^\s*\[`, "")
var urlSetting = jsre.MustCompile(`^\s*url\s*=\s*(\S+)\s*$`, "")
var urlWithScheme = jsre.MustCompile(`^[a-z][\w+.-]*:\/\/`, "i")

// The scp-like form Git accepts for SSH remotes: `[user@]host:owner/repository`.
var scpLikeRemote = jsre.MustCompile(`^(?:[^@/:]+@)?([^/:]+):\/*([^/\s]+)\/`, "")

const githubHost = "github.com"

// readText is fs.readFileSync(file, 'utf8') in a try: nil is `undefined`. The decoder is the standard library's, so a
// file with invalid UTF-8 gets one U+FFFD per run of bad bytes where Node gives one per maximal subpart.
func readText(fileSystem vfs.FS, file string) *string {
	bytes, ok := rule.ReadFileBytes(fileSystem, file)
	if !ok {
		return nil
	}
	text := strings.ToValidUTF8(string(bytes), "\uFFFD")
	return &text
}

// An entry pins its action only when its `ref` repeats the ref in its key and its `commit` is a whole object id. The
// second result is false where the TS returns undefined.
func lockedEntry(key any, value yamlkit.Node) (string, bool) {
	keyText, isString := key.(string)
	entry := yamlkit.AsMap(value)
	if !isString || entry == nil {
		return "", false
	}
	match := lockedAction.Exec(keyText)
	if match == nil {
		return "", false
	}
	ref := match.Groups[1]
	commit, isCommitString := entry.Get("commit", false).(string)
	if refValue, isRefString := entry.Get("ref", false).(string); !isRefString || refValue != ref ||
		!isCommitString || !lockedCommit.Test(commit) {
		return "", false
	}
	return keyText, true
}

// The `dependencies` map of the lock file. A document with any parse error, including a repeated key, pins nothing.
func lockedRefsIn(text *string) *jskit.Set[string] {
	refs := jskit.NewSet[string]()
	if text == nil {
		return refs
	}
	document := yamlkit.ParseDocument(*text, nil)
	if len(document.Errors) > 0 {
		return refs
	}
	dependencies, _ := document.Get("dependencies", false).(*yamlkit.Map)
	if dependencies == nil {
		return refs
	}
	for _, pair := range dependencies.Items {
		var key any
		if scalar := yamlkit.AsScalar(pair.Key); scalar != nil {
			key = scalar.Value
		}
		if locked, ok := lockedEntry(key, pair.Value); ok {
			refs.Add(locked)
		}
	}
	return refs
}

// githubOwnerOf is the owner in a github.com remote URL; any other host, including one that merely ends in github.com,
// gives none. The second result is false where the TS returns undefined.
func githubOwnerOf(url string) (string, bool) {
	if urlWithScheme.Test(url) {
		host, firstSegment, parsed := parseRemoteUrl(url)
		if !parsed || jskit.ToLowerCase(host) != githubHost || firstSegment == "" {
			return "", false
		}
		return jskit.ToLowerCase(firstSegment), true
	}
	scpLike := scpLikeRemote.Exec(url)
	if scpLike != nil && jskit.ToLowerCase(scpLike.Groups[1]) == githubHost {
		return jskit.ToLowerCase(scpLike.Groups[2]), true
	}
	return "", false
}

// parseRemoteUrl is `new URL(url)` for text that starts with `scheme://`, reduced to what githubOwnerOf reads: the
// hostname and `pathname.split('/')[1]`. parsed is false where the URL constructor throws (an empty host for a special
// scheme, an invalid port). Not modelled: percent-decoding and IDNA mapping of a special scheme's host, which only
// matter for a host that spells github.com in a disguise.
func parseRemoteUrl(url string) (hostname string, firstSegment string, parsed bool) {
	schemeEnd := strings.Index(url, "://")
	special := false
	switch jskit.ToLowerCase(url[:schemeEnd]) {
	case "http", "https", "ftp", "ws", "wss", "file":
		special = true
	}
	rest := url[schemeEnd+3:]
	if special && jskit.ToLowerCase(url[:schemeEnd]) != "file" {
		// The special authority ignore slashes state: `https:///github.com/x` has the host github.com.
		rest = strings.TrimLeft(rest, `/\`)
	}
	authorityEnd := strings.IndexAny(rest, "/?#")
	if special {
		authorityEnd = strings.IndexAny(rest, `/\?#`)
	}
	authority, remainder := rest, ""
	if authorityEnd >= 0 {
		authority, remainder = rest[:authorityEnd], rest[authorityEnd:]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	hostname = authority
	port := ""
	if strings.HasPrefix(authority, "[") {
		if closing := strings.Index(authority, "]"); closing >= 0 {
			hostname = authority[:closing+1]
			if strings.HasPrefix(authority[closing+1:], ":") {
				port = authority[closing+2:]
			} else if closing+1 != len(authority) {
				return "", "", false
			}
		}
	} else if colon := strings.LastIndex(authority, ":"); colon >= 0 {
		hostname, port = authority[:colon], authority[colon+1:]
	}
	if port != "" {
		// The port state takes ASCII digits only: Atoi alone would also accept a sign.
		number, err := strconv.Atoi(port)
		if err != nil || strings.Trim(port, "0123456789") != "" || number > 65535 {
			return "", "", false
		}
	}
	if special && hostname == "" {
		return "", "", false
	}
	return hostname, firstPathSegment(remainder, special), true
}

// firstPathSegment is `pathname.split('/')[1]` of the path in `remainder` (which starts at the path, query or fragment).
func firstPathSegment(remainder string, special bool) string {
	if end := strings.IndexAny(remainder, "?#"); end >= 0 {
		remainder = remainder[:end]
	}
	if special {
		remainder = strings.ReplaceAll(remainder, `\`, "/")
	}
	segments := []string{}
	for index, segment := range strings.Split(remainder, "/") {
		if index == 0 {
			continue
		}
		switch jskit.ToLowerCase(segment) {
		case ".", "%2e":
			continue
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(segments) > 0 {
				segments = segments[:len(segments)-1]
			}
			continue
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return ""
	}
	return encodePathSegment(segments[0])
}

// encodePathSegment applies the URL path percent-encode set to a path segment.
func encodePathSegment(segment string) string {
	var encoded strings.Builder
	for index := 0; index < len(segment); index++ {
		character := segment[index]
		if character <= 0x20 || character >= 0x7F || strings.IndexByte(`"<>`+"`{}", character) >= 0 {
			encoded.WriteString(fmt.Sprintf("%%%02X", character))
		} else {
			encoded.WriteByte(character)
		}
	}
	return encoded.String()
}

// The owner in the `origin` URL of .git/config, for a github.com remote only. The second result is false where the
// TS returns undefined.
func originOwnerOf(fileSystem vfs.FS, root string) (string, bool) {
	owner, hasOwner := "", false
	inOrigin := false
	config := ""
	if text := readText(fileSystem, tspath.CombinePaths(root, ".git", "config")); text != nil {
		config = *text
	}
	for _, line := range splitLines(config) {
		if sectionStart.Test(line) {
			inOrigin = originSection.Test(line)
		}
		if !inOrigin {
			continue
		}
		if match := urlSetting.Exec(line); match != nil && match.Groups[1] != "" {
			owner, hasOwner = githubOwnerOf(match.Groups[1])
		}
	}
	return owner, hasOwner
}

// WorkflowRepositoryWorkflowRepositories is workflowRepositories: repository facts for one scan. `lockFiles` maps each
// lock file the scan may read (an eligible project file) to the path to read it from; any other lock file is ignored.
// It is nil for the TS default `new Map()`.
func WorkflowRepositoryWorkflowRepositories(fileSystem vfs.FS, lockFiles *jskit.Map[string, string]) WorkflowRepositories {
	roots := coreproject.RepositoryRootCache{}
	lockedRefsByRoot := jskit.NewMap[string, *jskit.Set[string]]()
	type ownerFact struct {
		owner    string
		hasOwner bool
	}
	ownerByRoot := jskit.NewMap[string, ownerFact]()
	lockedRefs := func(root string) *jskit.Set[string] {
		if refs, cached := lockedRefsByRoot.Get(root); cached {
			return refs
		}
		var text *string
		if lockFiles != nil {
			if readPath, listed := lockFiles.Get(tspath.CombinePaths(root, lockFile)); listed {
				text = readText(fileSystem, readPath)
			}
		}
		refs := lockedRefsIn(text)
		lockedRefsByRoot.Set(root, refs)
		return refs
	}
	owner := func(root string) string {
		if !ownerByRoot.Has(root) {
			found, hasOwner := originOwnerOf(fileSystem, root)
			ownerByRoot.Set(root, ownerFact{owner: found, hasOwner: hasOwner})
		}
		fact, _ := ownerByRoot.Get(root)
		return fact.owner
	}
	return WorkflowRepositories{
		RelativePath: func(absoluteFile string, scanRoot string) string {
			return coreproject.RepositoryRelativePath(fileSystem, absoluteFile, scanRoot, roots)
		},
		Workflow: func(absoluteFile string) WorkflowRepository {
			root := coreproject.RepositoryRoot(fileSystem, tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(absoluteFile, "")), roots)
			// Without a repository root nothing shows which `.github/workflows` GitHub would read, so the file may run.
			if root == nil {
				return WorkflowRepository{RunsWorkflows: true, LockedRefs: jskit.NewSet[string]()}
			}
			relative := coreproject.RepositoryRelativePath(fileSystem, absoluteFile, *root, roots)
			return WorkflowRepository{
				RunsWorkflows: !workflowPath.Test(relative) || rootWorkflowPath.Test(relative),
				LockedRefs:    lockedRefs(*root),
				Owner:         owner(*root),
			}
		},
	}
}
