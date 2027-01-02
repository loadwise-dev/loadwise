// Package reportfp is `loadwise report-fp`: a privacy-safe, pre-filled GitHub false-positive issue URL. It sends
// nothing itself and never embeds source code or local file paths.
package reportfp

import (
	"errors"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/clihelp"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const issuesURL = "https://github.com/loadwise-dev/loadwise/issues/new"

const (
	defaultCommand  = "npx loadwise check"
	defaultExpected = "No warning (code is safe or intentional)"
	titleLength     = 60
)

var options = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "rule", Type: "string"},
	{Name: "command", Type: "string"},
	{Name: "expected", Type: "string"},
	{Name: "note", Type: "string"},
	{Name: "open", Type: "boolean"},
}

// Environment is what the issue form says it ran on.
type Environment struct {
	// Version is the package's, NodeVersion is process.version of the launcher ("" without one), Platform is
	// process.platform.
	Version, NodeVersion, Platform string
}

func (environment Environment) describe() string {
	if environment.NodeVersion == "" {
		return environment.Version + " (" + environment.Platform + ")"
	}
	return environment.Version + " (Node " + environment.NodeVersion + ", " + environment.Platform + ")"
}

// formEncode is how URLSearchParams writes a name or value.
func formEncode(text string) string {
	const hexadecimal = "0123456789ABCDEF"
	var encoded strings.Builder
	// A lone surrogate or a stray byte becomes U+FFFD.
	for _, character := range []byte(string([]rune(text))) {
		switch {
		case character == ' ':
			encoded.WriteByte('+')
		case character == '*' || character == '-' || character == '.' || character == '_' ||
			character >= '0' && character <= '9' || character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z':
			encoded.WriteByte(character)
		default:
			encoded.Write([]byte{'%', hexadecimal[character>>4], hexadecimal[character&0x0F]})
		}
	}
	return encoded.String()
}

// Issue is what the URL is built from; a nil field was not given.
type Issue struct {
	Rule                    string
	Command, Expected, Note *string
}

func sanitizedOr(text *string, fallback string) string {
	value := fallback
	if text != nil {
		value = *text
	}
	if sanitized := Sanitize(value); sanitized != "" {
		return sanitized
	}
	return fallback
}

// IssueURL validates the rule and builds a pre-filled `.github/ISSUE_TEMPLATE/false-positive.yml` URL.
func IssueURL(issue Issue, environment Environment) (string, error) {
	rule := jskit.Trim(issue.Rule)
	if rule == "" || data.Get().Rules.PillarOf(rule) == "" {
		return "", errors.New(`Unknown rule "` + issue.Rule +
			`". Pass the rule id from the Loadwise report (for example, array-repeated-find).`)
	}
	note := ""
	if issue.Note != nil && *issue.Note != "" {
		note = Sanitize(*issue.Note)
	}
	title, why := "false positive", "Describe why this pattern is safe or intentional (without project internals)."
	if note != "" {
		title, why = jskit.Slice(note, 0, titleLength), note
	}
	parameters := [][2]string{
		{"template", "false-positive.yml"},
		{"title", "[FP] " + rule + ": " + title},
		{"rule", rule},
		{"command", sanitizedOr(issue.Command, defaultCommand)},
		{"expected", sanitizedOr(issue.Expected, defaultExpected)},
		{"code", "// Replace with a minimal, anonymized 5-line repro (no proprietary code, file paths, or project names)"},
		{"why", why},
		{"version", environment.describe()},
	}
	encoded := make([]string, len(parameters))
	for index, parameter := range parameters {
		encoded[index] = formEncode(parameter[0]) + "=" + formEncode(parameter[1])
	}
	return issuesURL + "?" + strings.Join(encoded, "&"), nil
}

// Result is what the command prints. Open is the URL to open in a browser after printing, "" for none.
type Result struct {
	Stdout, Open string
}

// Run is runReportFp without opening the browser.
func Run(args []string, environment Environment) (Result, error) {
	parsed, err := lwconfig.ParseArgs(args, options)
	if err != nil {
		return Result{}, err
	}
	if parsed.Booleans["help"] {
		return Result{Stdout: clihelp.Text("report-fp") + "\n"}, nil
	}
	if len(parsed.Positionals) > 0 || parsed.Strings["rule"] == "" {
		return Result{}, errors.New(clihelp.Text("report-fp"))
	}
	given := func(name string) *string {
		if value, ok := parsed.Strings[name]; ok {
			return &value
		}
		return nil
	}
	url, err := IssueURL(Issue{parsed.Strings["rule"], given("command"), given("expected"), given("note")}, environment)
	if err != nil {
		return Result{}, err
	}
	result := Result{Stdout: "Privacy-safe false-positive issue link (review the form for any private details before submitting):\n" + url + "\n"}
	if parsed.Booleans["open"] {
		result.Open = url
		result.Stdout += "Opening in your default browser. Review and add a minimal anonymized snippet before submitting.\n"
	} else {
		result.Stdout += "Re-run with --open to launch this URL in your browser.\n"
	}
	return result, nil
}
