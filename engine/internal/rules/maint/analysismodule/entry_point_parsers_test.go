package analysismodule

import (
	"reflect"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// The expected values were produced by running the TypeScript functions of lib/maintainability/entry-points on the same
// inputs with Node.

func TestHtmlScriptEntries(test *testing.T) {
	cases := []struct {
		html     string
		expected []string
	}{
		{`<html><head><script type="module" src="/src/main.ts"></script><script src="./a.js"></script><script src="https://x/y.js"></script><!-- <script src="c.js"></script> --><script>var s="<script src='d.js'>"</script></head><body><svg><script src="e.js"></script></svg><SCRIPT SRC="F.ts" type="TEXT/JAVASCRIPT"></SCRIPT><script src="g.ts" type="text/x"></script><script src=h.ts/></body></html>`, []string{"/src/main.ts", "./a.js", "F.ts"}},
		{`<base href="/x/"><script src="a.js"></script>`, []string{}},
		{`<?xml version="1.0"?><script src="z.js"></script><![CDATA[ <script src="q.js"> ]]><template><script src="t.js"></script></template><script src="ü.js"></script><script src="k.mjs"></script>`, []string{"z.js", "k.mjs"}},
		{`<script src="a.js"></script><plaintext><script src="b.js"></script>`, []string{"a.js"}},
		{`<div <script src="a.js">`, []string{}},
	}
	for _, testCase := range cases {
		if got := htmlScriptEntries(testCase.html); !reflect.DeepEqual(got, testCase.expected) {
			test.Errorf("htmlScriptEntries(%q) = %q, want %q", testCase.html, got, testCase.expected)
		}
	}
}

func TestMochaScriptPaths(test *testing.T) {
	cases := []struct {
		script   string
		expected []string
	}{
		{`mocha --recursive "spec/**/*.js" && echo hi`, []string{"spec/**/*.js"}},
		{`mocha -r ./setup.js --require=babel-register --timeout 5000 test/a.js 'test/b.js' ; node x.js`, []string{"./setup.js", "babel-register", "test/a.js", "test/b.js"}},
		{`node_modules/.bin/mocha --file helper.js spec`, []string{"helper.js", "spec"}},
		{`npx mocha -t`, []string{}},
		{`cross-env X=1 mocha.cmd "a b.js"`, []string{"a", "b.js"}},
	}
	for _, testCase := range cases {
		if got := mochaScriptPaths(testCase.script); !reflect.DeepEqual(got, testCase.expected) {
			test.Errorf("mochaScriptPaths(%q) = %q, want %q", testCase.script, got, testCase.expected)
		}
	}
}

func TestMochaYamlPaths(test *testing.T) {
	cases := []struct {
		yaml     string
		expected []string
	}{
		{"spec: test/**/*.js\nfile:\n  - \"a.js\"\n  - b.js # c\nrequire: [x.js, 'y.js']\nother: 1\n  - z", []string{"test/**/*.js", "a.js", "b.js", "x.js", "y.js"}},
		{"spec:\r\n  - one\r\n  - \"two # not comment\" # real\nrequire: \"a#b\" #c\n", []string{"one", "two # not comment", "a#b"}},
		{"spec: 'it''s.js'\nfile: \"a\\\"b.js\"\n", []string{"it''s.js", "a\\\"b.js"}},
	}
	for _, testCase := range cases {
		if got := mochaYamlPaths(testCase.yaml); !reflect.DeepEqual(got, testCase.expected) {
			test.Errorf("mochaYamlPaths(%q) = %q, want %q", testCase.yaml, got, testCase.expected)
		}
	}
}

func TestWorkflowNodeEntries(test *testing.T) {
	cases := []struct {
		workflow string
		expected []string
	}{
		{"name: ci\njobs:\n  build:\n    steps:\n      - run: node scripts/a.ts\n      - name: x\n        run: |\n          node ./scripts/b.mjs --flag\n      - run: node --require ./r.js c.js\n      - run: node -e \"x\"\n      - uses: actions/checkout\n        run: node d.js\n      - run: node \"e.js\" &\n      - run: node -- f.ts\n      - run: node ../g.js\n",
			[]string{"scripts/a.ts", "scripts/b.mjs", "c.js", "e.js", "f.ts"}},
		{"jobs:\n  a:\n    defaults:\n      run:\n        working-directory: x\n    steps:\n      - run: node h.js\n  b:\n    steps:\n      - run: node --import tsx i.ts\n      - run: |\n          node j.js\n          echo\n      - run: node k.js # c\n",
			[]string{"i.ts", "k.js"}},
		{"defaults:\n  run: {}\njobs:\n  a:\n    steps:\n      - run: node h.js", []string{}},
	}
	for _, testCase := range cases {
		if got := workflowNodeEntries(testCase.workflow); !reflect.DeepEqual(got, testCase.expected) {
			test.Errorf("workflowNodeEntries(%q) = %q, want %q", testCase.workflow, got, testCase.expected)
		}
	}
}

func TestDockerNodeEntry(test *testing.T) {
	known := jskit.NewSet("server/index.js", "app/main.js", "src/a.ts")
	cases := []struct {
		text     string
		expected string
		found    bool
	}{
		{"FROM node:20\nWORKDIR /app\nCOPY server/index.js ./index.js\nCMD [\"node\", \"index.js\"]\n", "server/index.js", true},
		{"FROM node:20\nWORKDIR /app\nCOPY server/index.js /app/\nRUN echo\nENTRYPOINT [\"node\",\"/app/index.js\"]\n", "", false},
		{"FROM node\nCOPY app/main.js /srv/main.js\nENTRYPOINT [\"node\", \"/srv/main.js\"]\n", "app/main.js", true},
		{"FROM alpine\nCOPY app/main.js /srv/main.js\nCMD [\"node\", \"/srv/main.js\"]\n", "", false},
		{"# syntax=docker/dockerfile:1\nFROM node\nCOPY app/main.js /srv/main.js\nENTRYPOINT [\"node\", \"/srv/main.js\"]", "", false},
	}
	for _, testCase := range cases {
		text := testCase.text
		got, found := dockerNodeEntry(&text, ".", known)
		if got != testCase.expected || found != testCase.found {
			test.Errorf("dockerNodeEntry(%q) = %q %v, want %q %v", testCase.text, got, found, testCase.expected, testCase.found)
		}
	}
}

func TestLocalDockerBuild(test *testing.T) {
	cases := []struct {
		command  string
		expected dockerBuild
		found    bool
	}{
		{"docker build .", dockerBuild{"pkg", "pkg/Dockerfile"}, true},
		{"docker build -f docker/Dockerfile -t a:b ctx", dockerBuild{"pkg/ctx", "pkg/docker/Dockerfile"}, true},
		{"docker build -f /abs .", dockerBuild{}, false},
		{"docker build ../x", dockerBuild{"x", "x/Dockerfile"}, true},
		{"docker build -t x .", dockerBuild{"pkg", "pkg/Dockerfile"}, true},
	}
	for _, testCase := range cases {
		got, found := localDockerBuild(testCase.command, "pkg")
		if got != testCase.expected || found != testCase.found {
			test.Errorf("localDockerBuild(%q) = %+v %v, want %+v %v", testCase.command, got, found, testCase.expected, testCase.found)
		}
	}
}
