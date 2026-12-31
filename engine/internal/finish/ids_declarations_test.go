package finish

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const declarationCall = "return await fetch(u);"

// idsOfCalls are the ids of the findings on every line of `source` that is the flagged call.
func idsOfCalls(name, source string) []string {
	env := &Env{Cwd: `C:\repo`, Path: testEnv("").Path, Sources: memorySources{`C:\repo\` + name: source}}
	findings := []*jsv.Object{}
	for index, line := range strings.Split(source, "\n") {
		if strings.TrimSpace(line) != declarationCall {
			continue
		}
		findings = append(findings, jsv.NewObject(
			jsv.Member{Key: "file", Value: name},
			jsv.Member{Key: "line", Value: float64(index + 1)},
			jsv.Member{Key: "ruleId", Value: "rule"},
		))
	}
	env.AssignSourceIDs(findings, env.Cwd)
	ids := make([]string, len(findings))
	for index, finding := range findings {
		ids[index] = finding.Str("id")
	}
	return ids
}

func functionCalling(name string) string {
	return "export async function " + name + "(u: string) {\n  " + declarationCall + "\n}\n"
}

func TestDeclarationNamesInFindingIDs(t *testing.T) {
	expect := func(t *testing.T, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("ids %v, want %v", got, want)
		}
	}

	t.Run("a copy added above keeps the ids of the others", func(t *testing.T) {
		base := HashParts("rule", "b.ts", declarationCall)
		before := idsOfCalls("b.ts", functionCalling("a")+functionCalling("b"))
		expect(t, before, HashParts(base, "a"), HashParts(base, "b"))
		after := idsOfCalls("b.ts", functionCalling("z")+functionCalling("a")+functionCalling("b"))
		expect(t, after, append([]string{HashParts(base, "z")}, before...)...)
	})

	t.Run("class properties and object members are named", func(t *testing.T) {
		source := strings.Join([]string{
			"class Client {",
			"  async get(u: string) {",
			"    " + declarationCall,
			"  }",
			"  load = async (u: string) => {",
			"    " + declarationCall,
			"  };",
			"}",
			"const handlers = {",
			"  run: async (u: string) => {",
			"    " + declarationCall,
			"  },",
			"};",
		}, "\n")
		base := HashParts("rule", "c.ts", declarationCall)
		expect(t, idsOfCalls("c.ts", source),
			HashParts(base, "Client", "get"), HashParts(base, "Client", "load"), HashParts(base, "handlers", "run"))
	})

	t.Run("copies the names cannot tell apart are numbered", func(t *testing.T) {
		same := "export async function a(u: string) {\n  " + declarationCall + "\n  " + declarationCall + "\n}\n"
		base := HashParts("rule", "b.ts", declarationCall)
		expect(t, idsOfCalls("b.ts", same), base, base+"-2")
		vue := HashParts("rule", "c.vue", declarationCall)
		expect(t, idsOfCalls("c.vue", declarationCall+"\n"+declarationCall+"\n"), vue, vue+"-2")
		inA := HashParts(base, "a")
		expect(t, idsOfCalls("b.ts", same+functionCalling("b")), inA, inA+"-2", HashParts(base, "b"))
	})

	t.Run("every declaration of a large file is named", func(t *testing.T) {
		base := HashParts("rule", "many.ts", declarationCall)
		var source strings.Builder
		var want []string
		for index := range 128 {
			name := fmt.Sprintf("handler%d", index)
			source.WriteString(functionCalling(name))
			want = append(want, HashParts(base, name))
		}
		expect(t, idsOfCalls("many.ts", source.String()), want...)
	})
}
