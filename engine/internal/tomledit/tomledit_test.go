package tomledit

import (
	"strings"
	"testing"
)

func TestOwnTable(t *testing.T) {
	if OwnTable(Lines("broken = ]\n[mcp_servers.loadwise]\ncommand = \"node\"\n"), "loadwise") == nil {
		t.Error("an unmatched closing bracket hid the table")
	}
	table := OwnTable(Lines("[mcp_servers.fooxbar]\ncommand = \"wrong\"\n[mcp_servers.foo.bar]\ncommand = \"right\"\n"), "foo.bar")
	if table == nil || table.Header != "[mcp_servers.foo.bar]" {
		t.Errorf("table: %+v", table)
	}
	if OwnTable(Lines("[mcp_servers.fooxbar]\ncommand = \"wrong\"\n"), "foo.bar") != nil {
		t.Error("the name is not a pattern")
	}
}

func TestEscapedServersKeys(t *testing.T) {
	for _, text := range []string{
		`"mcp\u005fservers" = { loadwise = { command = "mine" } }`,
		`"mcp\U0000005Fservers".loadwise.command = "mine"`,
		"[other]\n[\"mcp\\u005fservers\"]\nloadwise.command = \"mine\"",
		"[\"\\u006dcp_servers\".loadwise]\ncommand = \"mine\"",
		"mcp_servers = {}",
		"[mcp_servers]\nloadwise.command = \"mine\"",
		"[mcp_servers.loadwise.env]\n",
	} {
		if !HasUneditableServers(Lines(text), nil) {
			t.Errorf("editable: %q", text)
		}
	}
	ordinary := "# \"mcp\\u005fservers\" = {}\n\"other\\u005fkey\" = \"mcp\\u005fservers.loadwise\""
	if HasUneditableServers(Lines(ordinary), nil) {
		t.Error("an ordinary string is not a key")
	}
}

func TestReplaceAndRemove(t *testing.T) {
	for _, quote := range []string{`"`, "'"} {
		for _, count := range []int{4, 5} {
			triple := strings.Repeat(quote, 3)
			prefix := "# [mcp_servers.loadwise]\nmessages = [" + triple + "\ncontent" + strings.Repeat(quote, count) + ", " +
				triple + "\nmessage" + triple + "]\n"
			header := "[mcp_servers.loadwise] # keep this comment"
			body := "args = [ # ]\n  [\"]\"],\n  [\n    [\"[\"],\n  ],\n]\ncommand = \"old\"\n"
			suffix := "[mcp_servers.other]\ncommand = \"other\"\n"
			text := prefix + header + "\n" + body + suffix
			lines := Lines(text)
			table := OwnTable(lines, "loadwise")
			if table == nil || HasUneditableServers(lines, table) {
				t.Fatalf("quote %s %d: %+v", quote, count, table)
			}
			block := Block([]Entry{{"command", "new"}}, "loadwise", table.Header)
			if got, want := WithTable(text, table, block), prefix+header+"\ncommand = \"new\"\n\n"+suffix; got != want {
				t.Errorf("got %q want %q", got, want)
			}
			if got := WithTable(text, table, ""); got != prefix+suffix {
				t.Errorf("removed: %q", got)
			}
		}
	}
	appended := WithTable("[a]\nb = 1\n\n\n", nil, Block([]Entry{{"args", []string{"-e", `"x"`}}}, "loadwise", ""))
	if want := "[a]\nb = 1\n\n[mcp_servers.loadwise]\nargs = [\"-e\", \"\\\"x\\\"\"]\n"; appended != want {
		t.Errorf("appended: %q", appended)
	}
}

func TestUpdatedKeepsWhatTheUserAdded(t *testing.T) {
	entries := []Entry{{"command", "node"}, {"args", []string{"new"}}}
	for _, check := range []struct{ table, want string }{
		{"[mcp_servers.loadwise]\n\"comm\\u0061nd\" = \"old\" # keep\n\"\\U00000061rgs\" = []\n'comm\\u0061nd' = 1\n",
			"[mcp_servers.loadwise]\ncommand = \"node\" # keep\nargs = [\"new\"]\n'comm\\u0061nd' = 1\n"},
		{"[mcp_servers.loadwise] # mine\n# why\nenv = { A = \"1\" }\n\"command\" = \"old\"  # keep\nargs = [\n  \"old\", # [\n] # end\ntools.x = \"\"\"\ncommand = 1\n\"\"\"\n\n",
			"[mcp_servers.loadwise] # mine\n# why\nenv = { A = \"1\" }\ncommand = \"node\"  # keep\nargs = [\"new\"] # end\ntools.x = \"\"\"\ncommand = 1\n\"\"\"\n"},
		{"[mcp_servers.loadwise]\ncommand = \"old\"\nenabled = false",
			"[mcp_servers.loadwise]\ncommand = \"node\"\nargs = [\"new\"]\nenabled = false\n"},
		{"[mcp_servers.loadwise]", "[mcp_servers.loadwise]\ncommand = \"node\"\nargs = [\"new\"]\n"},
	} {
		if got := Updated(check.table, entries); got != check.want {
			t.Errorf("got %q want %q", got, check.want)
		}
		if again := Updated(check.want, entries); again != check.want {
			t.Errorf("not stable: %q", again)
		}
	}
}

func TestFirstTableAfterByteOrderMark(t *testing.T) {
	const marker = "\ufeff"
	const header = "[mcp_servers.loadwise]\n"
	const other = "[other]\nvalue = true\n"
	current := marker + header + "command = \"old\"\n"
	text := current + other
	lines := Lines(text)
	table := OwnTable(lines, "loadwise")
	if table == nil || HasUneditableServers(lines, table) {
		t.Fatal("failed to recognize the first table")
	}
	entries := []Entry{{"command", "new"}}
	block := Updated(text[table.Start:table.End], entries)
	if got := WithTable(text, table, block); got != marker+header+"command = \"new\"\n\n"+other {
		t.Errorf("replacement: %q", got)
	}
	if got := WithTable(text, table, ""); got != marker+other {
		t.Errorf("removal: %q", got)
	}
	if got := Updated(current, entries); got != marker+block {
		t.Errorf("update: %q", got)
	}
	if !HasUneditableServers(Lines(marker+"mcp_servers = {}"), nil) {
		t.Error("missed an existing inline servers definition")
	}
}

func TestCommentsBelowTheTableAreNotPartOfIt(t *testing.T) {
	before, own := "[a]\nb = 1\n\n", "[mcp_servers.loadwise]\n# mine\ncommand = \"node\"\n\n"
	for _, after := range []string{"# about other\n\n# more\n[other]\nc = 1\n", "# the end\n", "[other]\n"} {
		text := before + own + after
		if got := WithTable(text, OwnTable(Lines(text), "loadwise"), ""); got != before+after {
			t.Errorf("removed: %q", got)
		}
	}
}
