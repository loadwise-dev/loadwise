package corejsonreact

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestEffectsRequireFreshArrayResults(t *testing.T) {
	const filename = "component.tsx"
	project := testprogram.New(t, map[string]string{filename: `import { useEffect, useState } from "react";
function Example(rows: number[], optional: number[] | undefined, cached: { map(): number[] }) {
  const [data, setData] = useState([]);
  const [title, setTitle] = useState("fixed");
  useEffect(() => setData(rows.map(row => row)));
  useEffect(() => setData(rows.slice()));
  useEffect(() => setData(rows["slice"]()));
  useEffect(() => setData(rows['map'](row => row)), void 0);
  useEffect(() => setTitle("fixed".slice()));
  useEffect(() => setTitle("fixed".concat("")));
  useEffect(() => setData(cached.map()));
  useEffect(() => setData(optional?.slice()));
  useEffect(() => setData(rows.map(row => row)), [rows]);
  useEffect(() => setData(rows.toSpliced(0, 1)));
  useEffect(() => setData([1].with(0, 2)));
  useEffect(() => setData(rows?.slice()));
}
function Other(undefined: number[]) {
  const [value, setValue] = useState([]);
  useEffect(() => setValue([]), undefined);
}
`}, func(options *core.CompilerOptions) {
		options.Lib = []string{"lib.es2023.d.ts"}
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "rel")
	var lines []int
	for _, finding := range checkReactBugs(context, filename, "") {
		if finding.RuleID() == "react-effect-sets-state-every-render" {
			lines = append(lines, finding.Line())
		}
	}
	if want := []int{5, 6, 7, 8, 14, 15, 16}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
