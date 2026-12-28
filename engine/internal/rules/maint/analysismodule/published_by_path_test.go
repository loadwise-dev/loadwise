package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestModulesPublishedByPath(t *testing.T) {
	const mapped = `{ "compilerOptions": { "paths": { "kit/*": ["./src/*"] } } }`
	for name, example := range map[string]struct {
		manifest, config string
		hidden           bool
	}{
		"own name mapped to the sources": {`{"name":"kit","version":"1.0.0","peerDependencies":{"react":"*"}}`, mapped, true},
		"published without peers":        {`{"name":"kit","version":"1.0.0","publishConfig":{"access":"public"}}`, mapped, true},
		"application":                    {`{"name":"kit","version":"1.0.0"}`, mapped, false},
		"package with an entry":          {`{"name":"kit","version":"1.0.0","main":"dist/index.js","peerDependencies":{"react":"*"}}`, mapped, false},
		"another name mapped":            {`{"name":"shop","version":"1.0.0","peerDependencies":{"react":"*"}}`, mapped, false},
		"private package":                {`{"name":"kit","version":"1.0.0","private":true,"peerDependencies":{"react":"*"}}`, mapped, false},
		"exports map":                    {`{"name":"kit","version":"1.0.0","exports":{".":"./dist/index.js"},"peerDependencies":{"react":"*"}}`, mapped, false},
		"no alias":                       {`{"name":"kit","version":"1.0.0","peerDependencies":{"react":"*"}}`, `{}`, false},
	} {
		project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(map[string]string{
			"/repo/package.json": example.manifest, "/repo/tsconfig.json": example.config,
		}, true)}
		published := rule.NewFinding("src/badge/index.ts", 1, 1, "unused-export", "message")
		site := rule.NewFinding("site/menu.ts", 1, 1, "unused-export", "message")
		putAside := rule.NewFinding("src/badge/badge_OLD.ts", 1, 1, "unreferenced-file", "message")
		explainPublishedByPath(project, []string{"package.json", "tsconfig.json"}, []*rule.Finding{published, site, putAside})
		if hidden := published.String("contextualReason") != ""; hidden != example.hidden || site.String("contextualReason")+putAside.String("contextualReason") != "" {
			t.Errorf("%s: reasons = %q, %q", name, published.String("contextualReason"), site.String("contextualReason"))
		}
	}
}
