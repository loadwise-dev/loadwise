// Package nodeargs reads a command line as node:util parseArgs does in its strict mode with positionals allowed, so
// the commands ported from the Node CLI accept the same command lines and report its errors in the same words.
package nodeargs

import (
	"slices"
	"strings"
)

// Option is one entry of parseArgs' options.
type Option struct {
	Name  string
	Short string
	// Boolean options take no value; every other option is a string option.
	Boolean bool
}

// Values are the parsed options and positionals. A repeated option keeps every value.
type Values struct {
	booleans    map[string]bool
	strings     map[string][]string
	Positionals []string
}

// Bool reports whether a boolean option was given.
func (values *Values) Bool(name string) bool { return values.booleans[name] }

// All returns every value of a string option.
func (values *Values) All(name string) []string { return values.strings[name] }

// Last returns the value of a string option given once or more, and whether it was given.
func (values *Values) Last(name string) (string, bool) {
	given := values.strings[name]
	if len(given) == 0 {
		return "", false
	}
	return given[len(given)-1], true
}

// Error is the TypeError parseArgs throws.
type Error struct {
	Message string
	// UnknownLong is the name, without dashes, of an unknown long option.
	UnknownLong string
}

func (e *Error) Error() string { return e.Message }

func unknownOption(raw string) *Error {
	name, _ := strings.CutPrefix(raw, "--")
	if name == raw {
		name = ""
	}
	return &Error{UnknownLong: name, Message: "Unknown option '" + raw +
		"'. To specify a positional argument starting with a '-', place it at the end of the command after '--', as in '-- \"" +
		raw + "\""}
}

func optionLabel(option Option) string {
	if option.Short != "" {
		return "-" + option.Short + ", --" + option.Name
	}
	return "--" + option.Name
}

type parser struct {
	args    []string
	options []Option
	index   int
	values  *Values
}

// Parse is parseArgs({ args, allowPositionals: true, options }).
func Parse(args []string, options []Option) (*Values, error) {
	p := &parser{args: args, options: options, values: &Values{booleans: map[string]bool{}, strings: map[string][]string{}}}
	for ; p.index < len(args); p.index++ {
		arg := args[p.index]
		switch {
		case arg == "--":
			p.values.Positionals = append(p.values.Positionals, args[p.index+1:]...)
			return p.values, nil
		case strings.HasPrefix(arg, "--"):
			if err := p.long(arg); err != nil {
				return nil, err
			}
		case len(arg) > 1 && arg[0] == '-':
			if err := p.shortGroup(arg); err != nil {
				return nil, err
			}
		default:
			p.values.Positionals = append(p.values.Positionals, arg)
		}
	}
	return p.values, nil
}

func (p *parser) find(match func(Option) bool) (Option, bool) {
	index := slices.IndexFunc(p.options, match)
	if index < 0 {
		return Option{}, false
	}
	return p.options[index], true
}

func (p *parser) long(arg string) error {
	name, inline, hasInline := strings.Cut(arg[2:], "=")
	option, known := p.find(func(option Option) bool { return option.Name == name })
	switch {
	case !known:
		return unknownOption("--" + name)
	case hasInline:
		return p.store(option, &inline)
	}
	value, err := p.separateValue(option, arg)
	if err != nil {
		return err
	}
	return p.store(option, value)
}

// shortGroup reads "-h", "-abc" and "-pvalue".
func (p *parser) shortGroup(arg string) error {
	for position := 1; position < len(arg); position++ {
		short := arg[position : position+1]
		option, known := p.find(func(option Option) bool { return option.Short == short })
		if !known {
			return unknownOption("-" + short)
		}
		if option.Boolean {
			if err := p.store(option, nil); err != nil {
				return err
			}
			continue
		}
		if rest := arg[position+1:]; rest != "" {
			return p.store(option, &rest)
		}
		value, err := p.separateValue(option, "-"+short)
		if err != nil {
			return err
		}
		return p.store(option, value)
	}
	return nil
}

// separateValue is the argument after a string option, which must not look like another option.
func (p *parser) separateValue(option Option, raw string) (*string, error) {
	if option.Boolean || p.index+1 >= len(p.args) {
		return nil, nil
	}
	p.index++
	next := p.args[p.index]
	if len(next) > 1 && next[0] == '-' {
		return nil, &Error{Message: "Option '" + raw + "' argument is ambiguous.\nDid you forget to specify the option argument for '" +
			raw + "'?\nTo specify an option argument starting with a dash use '" + raw + "=-XYZ'."}
	}
	return &next, nil
}

func (p *parser) store(option Option, value *string) error {
	switch {
	case option.Boolean && value != nil:
		return &Error{Message: "Option '" + optionLabel(option) + "' does not take an argument"}
	case option.Boolean:
		p.values.booleans[option.Name] = true
	case value == nil:
		return &Error{Message: "Option '" + optionLabel(option) + " <value>' argument missing"}
	default:
		p.values.strings[option.Name] = append(p.values.strings[option.Name], *value)
	}
	return nil
}
