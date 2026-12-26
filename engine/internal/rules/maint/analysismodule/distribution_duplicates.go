package analysismodule

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Confirm the actual duplicate pair after indexing. A source map alone cannot
// explain a third implementation or a duplicate in a different source file.
func distributionDuplicates(files vfs.FS, root string, findings []*rule.Finding) []*rule.Finding {
	root = strings.TrimSuffix(strings.ReplaceAll(root, "\\", "/"), "/")
	for _, finding := range findings {
		if finding.String("contextualReason") != "" || !strings.HasSuffix(finding.File(), ".js") {
			continue
		}
		sites := duplicateSites(finding)
		if len(sites) == 2 && (mappedOutput(files, root, sites[0], sites[1]) || mappedOutput(files, root, sites[1], sites[0])) {
			finding.Set("contextualReason", "The compiler output maps back to the other implementation. Change the original and rebuild.")
		}
	}
	return findings
}

func mappedOutput(files vfs.FS, root, file, original string) bool {
	if !strings.Contains(file, "dist-") || path.Base(file) != path.Base(original) {
		return false
	}
	sibling := sharedmisc.DistributionSibling(files, root, file)
	if sibling == "" || sibling != root+"/"+original {
		return false
	}
	output := root + "/" + file
	text := sharedmisc.ReadDistributionMetadata(files, output)
	if !strings.HasSuffix(strings.TrimSpace(text), "//# sourceMappingURL="+path.Base(file)+".map") {
		return false
	}
	var mapping struct {
		Version                    int
		File, SourceRoot, Mappings string
		Sources                    []string
	}
	metadata := sharedmisc.ReadDistributionMetadata(files, output+".map")
	return json.Unmarshal([]byte(metadata), &mapping) == nil && mapping.Version == 3 && mapping.File == path.Base(file) &&
		mapping.Mappings != "" && mapping.SourceRoot == "" && len(mapping.Sources) == 1 &&
		path.Join(path.Dir(output), mapping.Sources[0]) == sibling
}
