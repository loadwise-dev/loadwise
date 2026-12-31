package completion

// The completion scripts. Each file under shells/ is one script with placeholders where the commands and their scopes
// go.

import (
	"bytes"
	"embed"
	"encoding/json"
	"strconv"
	"strings"
)

//go:embed shells/*.txt
var templates embed.FS

type shellScript struct {
	name     string
	generate func(*model) string
}

var shells = []shellScript{
	{"bash", func(m *model) string { return lineScript("bash", "", m) }},
	{"zsh", func(m *model) string { return lineScript("zsh", "scope_", m) }},
	{"fish", fishScript},
	{"powershell", powershellScript},
}

func shellNames() []string {
	var names []string
	for _, shell := range shells {
		names = append(names, shell.name)
	}
	return names
}

// The placeholder of the one scope a template is written with.
const scopePlaceholder = "@ SCOPE@"

func words(values []string) string { return strings.Join(values, " ") }

// template is a script's lines without the final newline.
func template(shell string) []string {
	content, err := templates.ReadFile("shells/" + shell + ".txt")
	if err != nil {
		panic("completion: no script for " + shell)
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n"), "\n")
}

func (m *model) replacer() *strings.Replacer {
	return strings.NewReplacer("@CHECKERS@", words(m.checkers), "@CRASH@", crashFlag)
}

func (m *model) nestedNames(separator string) string {
	var names []string
	for _, named := range m.scopes {
		if strings.Contains(named.name, " ") {
			names = append(names, "'"+named.name+"'")
		}
	}
	return strings.Join(names, separator)
}

// lineScript writes bash and zsh, whose scopes take one line each. zsh reserves `options` and `path` as special
// parameters, so its variables take a prefix.
func lineScript(shell, prefix string, m *model) string {
	replacer := m.replacer()
	var script []string
	for _, line := range template(shell) {
		switch {
		case strings.HasPrefix(line, "    '"+scopePlaceholder+"') "):
			for _, named := range m.scopes {
				script = append(script, "    '"+named.name+"') "+
					prefix+"options='"+words(named.Options)+"'; "+prefix+"paths='"+words(named.Paths)+"'; "+
					prefix+"children='"+words(named.Subcommands)+"'; "+prefix+"operands='"+named.Operands+"'; "+
					prefix+"checker_options='"+words(named.CheckerOptions)+"'; "+
					prefix+"positional_checkers='"+strconv.FormatBool(named.PositionalCheckers)+"';;")
			}
			continue
		case strings.Contains(line, "'"+scopePlaceholder+"'"):
			line = strings.Replace(line, "'"+scopePlaceholder+"'", m.nestedNames("|"), 1)
		case strings.Contains(line, "@COMMANDS@"):
			line = strings.Replace(line, "@COMMANDS@", strings.Join(m.commands, "|"), 1)
		}
		script = append(script, replacer.Replace(line))
	}
	return strings.Join(script, "\n")
}

// A fish scope is its `case` line and the six `set` lines after it.
const fishScopeLines = 7

func fishScript(m *model) string {
	replacer := m.replacer()
	lines := template("fish")
	var script []string
	for index := 0; index < len(lines); index++ {
		line := lines[index]
		switch {
		case line == "    case '"+scopePlaceholder+"'":
			for _, named := range m.scopes {
				script = append(script, "    case '"+named.name+"'",
					"      set options "+words(named.Options),
					"      set paths "+words(named.Paths),
					"      set children "+words(named.Subcommands),
					"      set operands "+named.Operands,
					"      set checker_options "+words(named.CheckerOptions),
					"      set positional_checkers "+strconv.FormatBool(named.PositionalCheckers))
			}
			index += fishScopeLines - 1
			continue
		case strings.Contains(line, "'"+scopePlaceholder+"'"):
			line = strings.Replace(line, "'"+scopePlaceholder+"'", m.nestedNames(" "), 1)
		case strings.Contains(line, "@COMMANDS@"):
			line = strings.Replace(line, "@COMMANDS@", words(m.commands), 1)
		}
		script = append(script, replacer.Replace(line))
	}
	return strings.Join(script, "\n")
}

func encoded(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic("completion: " + err.Error())
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// modelJSON is JSON.stringify of the model, its scopes in their own order.
func modelJSON(m *model) string {
	scopes := make([]string, len(m.scopes))
	for index, named := range m.scopes {
		scopes[index] = encoded(named.name) + ":" + encoded(named.scope)
	}
	return `{"commands":` + encoded(m.commands) + `,"scopes":{` + strings.Join(scopes, ",") + `},"checkers":` +
		encoded(m.checkers) + `,"crashFlag":` + encoded(crashFlag) + `}`
}

func powershellScript(m *model) string {
	lines := template("powershell")
	for index, line := range lines {
		if strings.HasPrefix(line, `{"commands":`) {
			lines[index] = modelJSON(m)
		}
	}
	return strings.Join(lines, "\n")
}
