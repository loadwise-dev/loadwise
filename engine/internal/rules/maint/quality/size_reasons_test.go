package quality

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// sizeReason returns the reason of the only finding of the rule in the source.
func sizeReason(t *testing.T, source, file, ruleID string) string {
	t.Helper()
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	reason, found := "", 0
	for _, finding := range CheckSizeLimits(fileSystem, parseTypeScript(source, "/project/"+file), file, nil, nil) {
		if finding.RuleID() == ruleID {
			reason = finding.String("contextualReason")
			found++
		}
	}
	if found != 1 {
		t.Fatalf("%d %s findings, want 1", found, ruleID)
	}
	return reason
}

func repeatLines(count int, line string) string { return strings.Repeat(line+"\n", count) }

func TestLiteralModuleAcceptsJoinedTextAndNegativeNumbers(t *testing.T) {
	tests := []struct {
		name, line string
		hidden     bool
	}{
		{"text joined over lines", "note: 'a' +\n'b',", true},
		{"negative numbers", "town: [-1.5, 2],", true},
		{"calculated number", "town: 2 * 3,", false},
		{"text joined with an unknown name", "note: 'a' + suffix,", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := "export default {\n" + repeatLines(610, test.line) + "}\n"
			if reason := sizeReason(t, source, "src/map.ts", "large-module"); (reason != "") != test.hidden {
				t.Errorf("reason %q, want hidden %v", reason, test.hidden)
			}
		})
	}
}

func TestStorybookFileOverTheLimitOnlyThroughExamples(t *testing.T) {
	const meta = "export default { component: Menu };\n"
	examples := func(count, lines int) string {
		var text strings.Builder
		for index := range count {
			fmt.Fprintf(&text, "export const Example%d = {\n%s};\n", index, repeatLines(lines, "args: {},"))
		}
		return text.String()
	}
	tests := []struct {
		name, source, file string
		hidden             bool
	}{
		{"description by name", "const meta = { title: 'Menu' } satisfies Meta;\nexport default meta;\n" + examples(20, 40), "src/Menu.stories.tsx", true},
		{"examples beside sample data", meta + examples(10, 40) + repeatLines(300, "render();"), "src/Menu.stories.ts", true},
		{"logic over the limit by itself", meta + examples(20, 40) + repeatLines(601, "render();"), "src/Menu.stories.ts", false},
		{"few examples beside much logic", meta + examples(5, 40) + repeatLines(590, "render();"), "src/Menu.stories.ts", false},
		{"one example with all the code", meta + examples(1, 700), "src/Menu.stories.ts", false},
		{"exported class", meta + "export class Store {\n" + repeatLines(610, "value = 1;") + "}\n", "src/Menu.stories.ts", false},
		{"exports that are not all examples", "export default { component: Menu, excludeStories: /Data$/ };\n" + examples(20, 40), "src/Menu.stories.ts", false},
		{"no description", "export default Menu;\n" + examples(20, 40), "src/Menu.stories.ts", false},
		{"component named Story", meta + examples(20, 40), "src/Story.ts", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if reason := sizeReason(t, test.source, test.file, "large-module"); (reason != "") != test.hidden {
				t.Errorf("reason %q, want hidden %v", reason, test.hidden)
			}
		})
	}
}

func TestClassOfMembersWithoutLogic(t *testing.T) {
	members := func(count int, format string) string {
		var text strings.Builder
		for index := range count {
			text.WriteString(strings.ReplaceAll(format, "#", strconv.Itoa(index)) + "\n")
		}
		return text.String()
	}
	const getter, step = "getName#() { return this.name; }", "step#() { this.a(); this.b(); }"
	tests := []struct {
		name, body string
		hidden     bool
	}{
		{"wrapper around one object", members(40, "load#(value) { return this.client.load#('key', value); }"), true},
		{"contract stubs", members(40, "@Handler() load#(value) { throw new Error('Not implemented'); }"), true},
		{"accessors over one state call", members(20, "get item#() { return super.read('item#'); }\nset item#(value) { super.write('item#', value); }"), true},
		{"accessors over an own method", members(40, "get item#() { return this.read('item#'); }"), true},
		{"plain values with a few steps", members(40, getter) + members(8, step), true},
		{"endpoints", members(40, "@Get() load#(value) { return this.service.load#(value); }"), false},
		{"operations over an own method", members(40, "load#(value) { return this.post('/items/#', value); }"), false},
		{"facade over several objects", members(20, "load#(id) { return this.users.load#(id); }\nsave#(id) { return this.orders.save#(id); }"), false},
		{"operations over one request client", members(40, "load#(value) { return this.http.post('/items/#', value); }"), false},
		{"argument with logic", members(40, "load#(value) { return this.client.load#(value ? 1 : 2); }"), false},
		{"a fifth with logic", members(40, getter) + members(11, step), false},
		{"one very long member", members(40, getter) + "run() {\n" + repeatLines(300, "this.a();") + "}\n", false},
		{"long constructor", "constructor() {\n" + repeatLines(100, "this.a();") + "}\n" + members(40, getter), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if reason := sizeReason(t, "class Service {\n"+test.body+"}\n", "src/service.ts", "large-class"); (reason != "") != test.hidden {
				t.Errorf("reason %q, want hidden %v", reason, test.hidden)
			}
		})
	}
}

func TestRepositoryQueriesAndSharedWrites(t *testing.T) {
	var queries strings.Builder
	for index := range DefaultLimits.LargeClassMembers {
		fmt.Fprintf(&queries, "load%d(id: string) { return this.reader.find({id}); }\n", index)
	}
	const repository = "class UsersRepository { constructor(private reader: Client, private readonly writer: Client) {}\n"
	for _, sample := range []struct {
		member string
		hidden bool
	}{
		{"save(id: string) { return this.writer.save(this.load0(id)); }", true},
		{"save(id: string) { return this['writer'].save(this.load0(id)); }", true},
		{"switchTenant(next: Client) { this.reader = next; }", false},
		{"switchTenant(next: Client) { this['reader'] = next; }", false},
		{"private revision = 0;", false},
	} {
		source := repository + queries.String() + sample.member + "\n}"
		if reason := sizeReason(t, source, "src/users.repository.ts", "large-class"); (reason != "") != sample.hidden {
			t.Errorf("%s: reason %q, want hidden %v", sample.member, reason, sample.hidden)
		}
	}
}

func TestCallbacksWithFixedParameters(t *testing.T) {
	const callback = "(match, year, month, day, hour, minute) => year"
	tests := []struct {
		name, source string
		hidden       bool
	}{
		{"expression literal", "text.replace(/(a)(b)(c)(d)(e)/, " + callback + ")", true},
		{"selector for each parameter", "createSelector([a, b, c, d, e, f], " + callback + ")", true},
		{"fewer selectors", "createSelector([a, b, c], " + callback + ")", false},
		{"list for another function", "register([a, b, c, d, e, f], " + callback + ")", false},
		{"own replace function", "replace(/(a)(b)(c)(d)(e)/, " + callback + ")", false},
		{"other first argument", "editor.replace(range, " + callback + ")", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if reason := sizeReason(t, test.source, "src/date.ts", "long-parameter-list"); (reason != "") != test.hidden {
				t.Errorf("reason %q, want hidden %v", reason, test.hidden)
			}
		})
	}
}
