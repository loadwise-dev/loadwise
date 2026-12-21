package text

import "testing"

func TestStyleSectionHeader(t *testing.T) {
	if got := StyleSectionHeader("Performance", false); got != "== Performance ==" {
		t.Fatalf("plain = %q", got)
	}
	want := "\x1b[1;36m━━ Performance \x1b[2;36m" + "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" + "\x1b[0m"
	if got := StyleSectionHeader("Performance", true); got != want {
		t.Fatalf("colored = %q, want %q", got, want)
	}
	longTitle := "A Very Long Section Title That Exceeds Fifty Two Characters Easily"
	wantLong := "\x1b[1;36m━━ " + longTitle + " \x1b[2;36m━━━━\x1b[0m"
	if got := StyleSectionHeader(longTitle, true); got != wantLong {
		t.Fatalf("long colored = %q, want %q", got, wantLong)
	}
}

func TestStyleTerminalLine(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "single finding with message",
			in:   "src/a.ts:10:2 [perf-rule #abc123] high: slow loop",
			want: "\x1b[36msrc/a.ts:10:2\x1b[0m \x1b[1;37m[perf-rule #abc123]\x1b[0m \x1b[31m\x1b[1mhigh\x1b[0m\x1b[2m:\x1b[0m slow loop",
		},
		{
			name: "single finding without message",
			in:   "src/a.ts:10:2 [perf-rule #abc123] critical",
			want: "\x1b[36msrc/a.ts:10:2\x1b[0m \x1b[1;37m[perf-rule #abc123]\x1b[0m \x1b[1;31mcritical\x1b[0m",
		},
		{
			name: "single finding empty message",
			in:   "src/a.ts:10 [rule] medium: ",
			want: "\x1b[36msrc/a.ts:10\x1b[0m \x1b[1;37m[rule]\x1b[0m \x1b[1;33mmedium\x1b[0m\x1b[2m:\x1b[0m ",
		},
		{
			name: "grouped finding with count",
			in:   "[rule-a] low (3 findings)",
			want: "\x1b[1;37m[rule-a]\x1b[0m \x1b[2;36mlow\x1b[0m \x1b[2m(3 findings)\x1b[0m",
		},
		{
			name: "grouped finding location",
			in:   "  src/a.ts:5:1 #deadbeef",
			want: "  \x1b[36msrc/a.ts:5:1\x1b[0m\x1b[35m #deadbeef\x1b[0m",
		},
		{
			name: "diff add line",
			in:   "    + const x = 1;",
			want: "\x1b[32m    + const x = 1;\x1b[0m",
		},
		{
			name: "diff del line",
			in:   "    - const x = 2;",
			want: "\x1b[31m    - const x = 2;\x1b[0m",
		},
		{
			name: "fix all command",
			in:   "Fix all: npx loadwise perf --fix --only abc123",
			want: "\x1b[2mFix all:\x1b[0m \x1b[1;36mnpx loadwise perf --fix --only abc123\x1b[0m",
		},
		{
			name: "why label",
			in:   "  Why: allocates per item",
			want: "  \x1b[2;36mWhy:\x1b[0m allocates per item",
		},
		{
			name: "clean summary",
			in:   "Performance: 5 source files checked, 0 findings",
			want: "\x1b[1;32m✓ Performance: 5 source files checked, 0 findings\x1b[0m",
		},
		{
			name: "nonzero summary",
			in:   "Performance: 5 source files checked, 2 findings",
			want: "\x1b[1;33mPerformance: 5 source files checked, 2 findings\x1b[0m",
		},
		{
			name: "plain line unchanged",
			in:   "    continued explanation text",
			want: "    continued explanation text",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StyleTerminalLine(tc.in, true); got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
			if got := StyleTerminalLine(tc.in, false); got != tc.in {
				t.Fatalf("disabled got %q, want %q", got, tc.in)
			}
		})
	}
}

func TestStyleTerminalTextPreservesTrailingNewline(t *testing.T) {
	in := "  Why: one\n  Why: two\n"
	want := "  \x1b[2;36mWhy:\x1b[0m one\n  \x1b[2;36mWhy:\x1b[0m two\n"
	if got := StyleTerminalText(in, true); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	inNoNL := "  Why: one\n  Why: two"
	wantNoNL := "  \x1b[2;36mWhy:\x1b[0m one\n  \x1b[2;36mWhy:\x1b[0m two"
	if got := StyleTerminalText(inNoNL, true); got != wantNoNL {
		t.Fatalf("got %q, want %q", got, wantNoNL)
	}
}

func TestCheckTextWithColor(t *testing.T) {
	count := 0
	opts := CheckOptions{
		ProjectPath: ".",
		Selected:    []Checker{{Name: "perf", Title: "Performance", JSONKey: "performance"}},
		Color:       true,
	}
	runs := []*ChildRun{{
		Code:         0,
		Stdout:       "2 source file(s) checked, 0 finding(s).\n",
		FindingCount: &count,
	}}
	stdout, stderr := CheckText(opts, runs, 0)
	if stderr != "" {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
	want := StyleSectionHeader("Performance", true) + "\n\x1b[1;32m✓ Performance: 2 source files checked, 0 findings.\x1b[0m\n"
	if stdout != want {
		t.Fatalf("got  %q\nwant %q", stdout, want)
	}
}
