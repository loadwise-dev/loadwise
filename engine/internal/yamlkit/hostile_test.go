package yamlkit

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// Each input is within the size a scanned file may have. The limit is far above the milliseconds a linear pass takes
// and far below the 10 seconds to minutes the quadratic versions took.
const (
	hostileTimeLimit = 8 * time.Second
	hostileAttempts  = 3
)

func numberedLines(count int, line func(index int) string) string {
	var text strings.Builder
	for index := range count {
		text.WriteString(line(index))
	}
	return text.String()
}

func TestLargeInputsStayLinear(t *testing.T) {
	comment := func(int) string { return "# comment\n" }
	inputs := map[string]string{
		"map keys":        numberedLines(60_000, func(index int) string { return "key" + strconv.Itoa(index) + ": 1\n" }),
		"omap keys":       "!!omap\n" + numberedLines(60_000, func(index int) string { return "- key" + strconv.Itoa(index) + ": 1\n" }),
		"document head":   numberedLines(100_000, comment) + "a: 1\n",
		"document tail":   "a: 1\n...\n" + numberedLines(100_000, comment),
		"flow comments":   "[a\n" + numberedLines(100_000, comment) + "]\n",
		"blank lines":     "a: # comment\n" + strings.Repeat("\n", 900_000) + "  # comment\n  b\n",
		"documents":       strings.Repeat("---\nabcdefgh: 1\n", 20_000),
		"errors one line": "[" + strings.Repeat(",", 300_000),
		"aliases": numberedLines(1000, func(index int) string { return "a" + strconv.Itoa(index) + ": &a" + strconv.Itoa(index) + " 1\n" }) +
			"b: &b [" + numberedLines(50_000, func(index int) string { return "*a" + strconv.Itoa(index%1000) + ", " }) + "]\nc: *b\n",
	}
	for name, source := range inputs {
		t.Run(name, func(t *testing.T) {
			// A busy machine can slow one attempt down; a quadratic pass is slow every time.
			var elapsed time.Duration
			for range hostileAttempts {
				start := time.Now()
				ParseAllDocuments(source, nil)
				doc := ParseDocument(source, nil)
				_, _ = doc.ToJS(nil)
				if elapsed = time.Since(start); elapsed <= hostileTimeLimit {
					return
				}
			}
			t.Fatalf("%d bytes took %v", len(source), elapsed)
		})
	}
}

// A Go stack overflow ends the process; npm yaml reports RESOURCE_EXHAUSTION and goes on.
func TestDeepNestingIsAnError(t *testing.T) {
	for name, source := range map[string]string{
		"flow":  strings.Repeat("[", 1<<20),
		"block": strings.Repeat("- ", 1<<19) + "a\nb: 1",
	} {
		t.Run(name, func(t *testing.T) {
			options := NewOptions()
			options.PrettyErrors = false
			for _, yamlError := range ParseDocument(source, options).Errors {
				if yamlError.Code == CodeResourceExhaustion {
					return
				}
			}
			t.Fatal("expected a RESOURCE_EXHAUSTION error")
		})
	}
	nested := ParseDocument(strings.Repeat("[", 500)+strings.Repeat("]", 500), nil)
	if len(nested.Errors) != 0 {
		t.Fatalf("500 levels should parse: %v", nested.Errors[0])
	}
}

func TestDuplicateKeysPastTheListedOnes(t *testing.T) {
	source := numberedLines(40, func(index int) string { return "key" + strconv.Itoa(index) + ": 1\n" }) + "1: a\n1.0: b\n\"1\": c\n.nan: d\n.nan: e\nkey3: 2\n~: f\n~: g\n"
	var lines []int
	for _, yamlError := range ParseDocument(source, nil).Errors {
		if yamlError.Code != CodeDuplicateKey {
			t.Fatalf("unexpected error %v", yamlError)
		}
		lines = append(lines, yamlError.LinePos[0].Line)
	}
	if len(lines) != 3 || lines[0] != 42 || lines[1] != 46 || lines[2] != 48 {
		t.Fatalf("duplicate keys on lines %v, want [42 46 48]", lines)
	}
}

func TestAliasUsesTheLastAnchorBeforeIt(t *testing.T) {
	doc := parseWorkflow(t, "a: &x 1\nb: *x\nc: &x 2\nd: *x\n")
	root := AsMap(doc.Contents)
	for key, want := range map[string]any{"b": 1.0, "d": 2.0} {
		target := AsScalar(AsAlias(root.GetNode(key)).Resolve(doc))
		if target == nil || target.Value != want {
			t.Fatalf("%s resolved to %v, want %v", key, target, want)
		}
	}
	early := parseWorkflow(t, "a: *x\nb: &x 1\n")
	if target := AsAlias(AsMap(early.Contents).GetNode("a")).Resolve(early); target != nil {
		t.Fatalf("an alias before its anchor resolved to %v", target)
	}
}
