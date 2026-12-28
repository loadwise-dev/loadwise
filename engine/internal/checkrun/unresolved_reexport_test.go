package checkrun

import (
	"path/filepath"
	"testing"
	"time"
)

// An ES module that imports a package through a CommonJS file, before the package is installed.
func TestReexportOfMissingPackageDoesNotHangTheScan(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"shared-react","type":"module"}`,
		"tsconfig.json": `{"compilerOptions":{"module":"nodenext","strict":true,"jsx":"react-jsx","esModuleInterop":true},"include":["*"]}`,
		"shared.d.cts":  "import React = require('react');\nexport = React;\n",
		"list.tsx": "import * as React from './shared.cjs';\nexport class List extends React.Component<{ items: { id: string }[] }> {\n" +
			"  render() {\n    const names = this.props.items.map((item) => item.id);\n" +
			"    return names.map((name, index) => <b key={index}>{name}</b>);\n  }\n}\n",
	})
	t.Chdir(project)
	finished := make(chan *Result, 1)
	go func() {
		result, err := RunStandalone(Options{Cwd: project, Argv: []string{"perf"}, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
		if err != nil {
			t.Error(err)
		}
		finished <- result
	}()
	select {
	case result := <-finished:
		if result.Code == 2 {
			t.Fatalf("exit %d, stderr %q", result.Code, result.Stderr)
		}
	case <-time.After(time.Minute):
		t.Fatal("the scan did not end")
	}
}
