package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestBaseWithAnotherSeparatorReportsItsOwnOptOut(t *testing.T) {
	const loose = `"compilerOptions":{"strict":false}`
	for _, base := range []string{"tsconfig-base.json", "tsconfig_common.json"} {
		assertStrictSolutionFindings(t, map[string]string{
			base:                     `{` + loose + `}`,
			"app/tsconfig.json":      `{"extends":"../` + base + `","include":["src"]}`,
			"library/tsconfig.json":  `{"extends":"../` + base + `",` + loose + `}`,
			"strict/tsconfig.json":   `{"extends":"../` + base + `","compilerOptions":{"strict":true}}`,
			"tsconfig-test.json":     `{` + loose + `}`,
			"app/mytsconfig-ui.json": `{` + loose + `}`,
		}, "", []string{"library/tsconfig.json:1", base + ":1"})
	}
}

// A child leaves the opt-out to its base only when the scan reports the base.
func TestChildKeepsTheOptOutOfAnUnreportedBase(t *testing.T) {
	const loose = `{"compilerOptions":{"strict":false}}`
	for _, sample := range []struct {
		name, scope string
		configs     map[string]string
		want        []string
	}{
		{"base outside the scan", "app/", map[string]string{
			"tsconfig-base.json": loose, "app/tsconfig.json": `{"extends":"../tsconfig-base.json"}`}, []string{"tsconfig.json:1"}},
		{"base of tests", "", map[string]string{
			"tsconfig-test.json": loose, "tsconfig.json": `{"extends":"./tsconfig-test.json"}`}, []string{"tsconfig.json:1"}},
		{"base that never sets strict", "", map[string]string{
			"package.json":       `{"devDependencies":{"typescript":"5.9.2"}}`,
			"tsconfig-base.json": `{"compilerOptions":{"target":"es2022"}}`,
			"app/tsconfig.json":  `{"extends":"../tsconfig-base.json","include":["src"]}`}, []string{"app/tsconfig.json:1"}},
		{"second base turns it off", "", map[string]string{
			"tsconfig-base.json": `{"compilerOptions":{"strict":true}}`, "tsconfig-loose.json": loose,
			"tsconfig.json": `{"extends":["./tsconfig-base.json","./tsconfig-loose.json"]}`}, []string{"tsconfig-loose.json:1"}},
		{"base turns off another check", "", map[string]string{
			"tsconfig-base.json": `{"compilerOptions":{"noImplicitAny":false}}`,
			"app/tsconfig.json":  `{"extends":"../tsconfig-base.json","compilerOptions":{"strictNullChecks":false}}`,
		}, []string{"app/tsconfig.json:1", "tsconfig-base.json:1"}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			assertStrictSolutionFindings(t, sample.configs, sample.scope, sample.want)
		})
	}
}

func TestChildKeepsTheOptOutOfAnInstalledBase(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/repo/.git/HEAD": "",
		"/repo/node_modules/preset/tsconfig-base.json": `{"compilerOptions":{"strict":false}}`,
		"/repo/tsconfig.json":                          `{"extends":"./node_modules/preset/tsconfig-base.json"}`,
	}, true)
	if got := len(CheckTsconfigStrictness(files, "/repo", []string{"tsconfig.json"})); got != 1 {
		t.Errorf("got %d findings on the child, want 1", got)
	}
}
