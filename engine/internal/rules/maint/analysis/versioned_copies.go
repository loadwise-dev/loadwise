package analysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

const versionPlaceholder = "<version>"

var versionFolder = jsre.MustCompile(`^v\d+$`, "")
var versionFilePart = jsre.MustCompile(`\.(v\d+(?:\.\d+)*)(?=\.)`, "")

// areVersionedCopies reports whether the copies sit at the same path of different versions: `nodes/Slack/v1/send.ts`
// and `nodes/Slack/v2/send.ts`, or `post.workflow.v1.0.6.ts` and `post.workflow.v1.0.7.ts`. Test code is not released,
// so its copies can share a helper.
func areVersionedCopies(locations []model.SourceLocation) bool {
	seenVersions := map[string]bool{}
	sharedPath := ""
	for index, location := range locations {
		if sharedmisc.TestPathKindOf(location.File) != sharedmisc.TestPathNone {
			return false
		}
		path, version := withoutVersion(location.File)
		if version == "" || seenVersions[version] || (index > 0 && path != sharedPath) {
			return false
		}
		seenVersions[version] = true
		sharedPath = path
	}
	return true
}

// withoutVersion replaces the version folders and the version part of the file name. A file often repeats the version
// of its folder in its own name (`V1/SlackV1.node.ts`), so that goes too.
func withoutVersion(file string) (path string, version string) {
	segments := strings.Split(strings.ToLower(file), "/")
	fileName := &segments[len(segments)-1]
	versions := []string{}
	for index, folder := range segments[:len(segments)-1] {
		if versionFolder.Test(folder) {
			versions = append(versions, folder)
			segments[index] = versionPlaceholder
			*fileName = strings.ReplaceAll(*fileName, folder, versionPlaceholder)
		}
	}
	// A schema folder can hold one file for each version: actor/v1.ts and actor/v2.ts.
	if stem, extension, _ := strings.Cut(*fileName, "."); versionFolder.Test(stem) {
		versions = append(versions, stem)
		*fileName = versionPlaceholder + "." + extension
	}
	*fileName = versionFilePart.Replace(*fileName, func(match *jsre.Match) string {
		part, _ := match.Group(1)
		versions = append(versions, part)
		return "." + versionPlaceholder
	})
	return strings.Join(segments, "/"), strings.Join(versions, "/")
}
