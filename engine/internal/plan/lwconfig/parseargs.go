package lwconfig

import (
	"errors"
	"slices"
	"strings"
)

// parsedArgs is what node:util parseArgs returns for the check options: values by option name and positionals.
type parsedArgs struct {
	booleans    map[string]bool
	strings     map[string]string
	multiples   map[string][]string
	positionals []string
}

func findOption(options []checkOption, name string) (checkOption, bool) {
	for _, option := range options {
		if option.Name == name {
			return option, true
		}
	}
	return checkOption{}, false
}

func findShortOption(options []checkOption, short string) (checkOption, bool) {
	for _, option := range options {
		if option.Short != "" && option.Short == short {
			return option, true
		}
	}
	return checkOption{}, false
}

// parseArgsError is the TypeError parseArgs throws; code is its Node error code.
type parseArgsError struct {
	code    string
	message string
}

func (e *parseArgsError) Error() string { return e.message }

func unknownOption(raw string) error {
	return &parseArgsError{"ERR_PARSE_ARGS_UNKNOWN_OPTION", "Unknown option '" + raw +
		"'. To specify a positional argument starting with a '-', place it at the end of the command after '--', as in '-- \"" +
		raw + "\""}
}

func optionLabel(option checkOption) string {
	if option.Short != "" {
		return "-" + option.Short + ", --" + option.Name
	}
	return "--" + option.Name
}

// Option is one entry of the options parseArgs takes.
type Option = checkOption

// ParsedArgs is what parseArgs returns: values by option name and positionals. A parse failure is an *Error with the
// message parseArgs throws.
type ParsedArgs struct {
	Booleans    map[string]bool
	Strings     map[string]string
	Multiples   map[string][]string
	Positionals []string
}

// ParseArgs is parseArgs({ args, allowPositionals: true, options }) of node:util in its strict mode.
func ParseArgs(args []string, options []Option) (*ParsedArgs, error) {
	parsed, err := parseValues(args, options)
	var failure *parseArgsError
	if errors.As(err, &failure) {
		return nil, &Error{Message: failure.message, Usage: failure.code == "ERR_PARSE_ARGS_INVALID_OPTION_VALUE"}
	}
	if err != nil {
		return nil, err
	}
	return &ParsedArgs{parsed.booleans, parsed.strings, parsed.multiples, parsed.positionals}, nil
}

// parseCheckValues is parseArgs({ args, allowPositionals: true, options: checkOptions }) in its strict mode.
func parseCheckValues(args []string) (*parsedArgs, error) {
	// Both spellings of a repeated selector have the same meaning as one comma-separated list.
	options := slices.Clone(registry().CheckOptions)
	for index, option := range options {
		if option.Name == "only" || option.Name == "skip" {
			options[index].Multiple = true
		}
	}
	parsed, err := parseValues(args, options)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"only", "skip"} {
		if values, present := parsed.multiples[name]; present {
			parsed.strings[name] = strings.Join(values, ",")
		}
	}
	return parsed, nil
}

// argumentReader is one parse in progress: index is the argument being read.
type argumentReader struct {
	args    []string
	options []Option
	index   int
	result  *parsedArgs
}

func parseValues(args []string, options []Option) (*parsedArgs, error) {
	result := &parsedArgs{booleans: map[string]bool{}, strings: map[string]string{}, multiples: map[string][]string{}}
	reader := argumentReader{args: args, options: options, result: result}
	for ; reader.index < len(args); reader.index++ {
		arg := args[reader.index]
		var err error
		switch {
		case arg == "--":
			result.positionals = append(result.positionals, args[reader.index+1:]...)
			return result, nil
		case strings.HasPrefix(arg, "--"):
			err = reader.long(arg)
		case len(arg) > 1 && arg[0] == '-':
			err = reader.shortGroup(arg)
		default:
			result.positionals = append(result.positionals, arg)
		}
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// long reads `--name` or `--name=value`.
func (reader *argumentReader) long(arg string) error {
	name, inline, hasInline := strings.Cut(arg[2:], "=")
	option, known := findOption(reader.options, name)
	if !known {
		return unknownOption("--" + name)
	}
	if hasInline {
		return reader.store(option, &inline)
	}
	value, err := reader.takeValue(option, arg)
	if err != nil {
		return err
	}
	return reader.store(option, value)
}

// shortGroup reads `-abc`; a string option takes the rest of the group, or the next argument, as its value.
func (reader *argumentReader) shortGroup(arg string) error {
	for position := 1; position < len(arg); position++ {
		short := arg[position : position+1]
		option, known := findShortOption(reader.options, short)
		if !known {
			return unknownOption("-" + short)
		}
		if option.Type == "string" {
			return reader.shortValue(option, short, arg[position+1:])
		}
		if err := reader.store(option, nil); err != nil {
			return err
		}
	}
	return nil
}

func (reader *argumentReader) shortValue(option checkOption, short, rest string) error {
	if rest != "" {
		return reader.store(option, &rest)
	}
	value, err := reader.takeValue(option, "-"+short)
	if err != nil {
		return err
	}
	return reader.store(option, value)
}

func (reader *argumentReader) store(option checkOption, value *string) error {
	if option.Type == "boolean" {
		if value != nil {
			return &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + optionLabel(option) + "' does not take an argument"}
		}
		reader.result.booleans[option.Name] = true
		return nil
	}
	if value == nil {
		return &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + optionLabel(option) + " <value>' argument missing"}
	}
	if option.Multiple {
		reader.result.multiples[option.Name] = append(reader.result.multiples[option.Name], *value)
	} else {
		reader.result.strings[option.Name] = *value
	}
	return nil
}

// takeValue is the separate argument after a string option, which must not look like another option.
func (reader *argumentReader) takeValue(option checkOption, raw string) (*string, error) {
	if option.Type != "string" || reader.index+1 >= len(reader.args) {
		return nil, nil
	}
	next := reader.args[reader.index+1]
	reader.index++
	if len(next) > 1 && next[0] == '-' {
		// A short option consumes the entire suffix, including the '=' in -p=-XYZ.
		return nil, &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + raw +
			"' argument is ambiguous.\nDid you forget to specify the option argument for '" + raw +
			"'?\nTo specify an option argument starting with a dash use '--" + option.Name + "=-XYZ'."}
	}
	return &next, nil
}
