package lwconfig

import (
	"errors"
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
	return parseValues(args, registry().CheckOptions)
}

func parseValues(args []string, options []Option) (*parsedArgs, error) {
	result := &parsedArgs{booleans: map[string]bool{}, strings: map[string]string{}, multiples: map[string][]string{}}
	store := func(option checkOption, value *string) error {
		if option.Type == "boolean" {
			if value != nil {
				return &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + optionLabel(option) + "' does not take an argument"}
			}
			result.booleans[option.Name] = true
			return nil
		}
		if value == nil {
			return &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + optionLabel(option) + " <value>' argument missing"}
		}
		if option.Multiple {
			result.multiples[option.Name] = append(result.multiples[option.Name], *value)
		} else {
			result.strings[option.Name] = *value
		}
		return nil
	}
	// takeValue is the separate argument after a string option, which must not look like another option.
	takeValue := func(option checkOption, raw string, index *int) (*string, error) {
		if option.Type != "string" || *index+1 >= len(args) {
			return nil, nil
		}
		next := args[*index+1]
		*index++
		if len(next) > 1 && next[0] == '-' {
			return nil, &parseArgsError{"ERR_PARSE_ARGS_INVALID_OPTION_VALUE", "Option '" + raw +
				"' argument is ambiguous.\nDid you forget to specify the option argument for '" + raw +
				"'?\nTo specify an option argument starting with a dash use '" + raw + "=-XYZ'."}
		}
		return &next, nil
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--":
			result.positionals = append(result.positionals, args[index+1:]...)
			return result, nil
		case strings.HasPrefix(arg, "--"):
			name, inline, hasInline := strings.Cut(arg[2:], "=")
			option, known := findOption(options, name)
			if !known {
				return nil, unknownOption("--" + name)
			}
			if hasInline {
				if err := store(option, &inline); err != nil {
					return nil, err
				}
				continue
			}
			value, err := takeValue(option, arg, &index)
			if err != nil {
				return nil, err
			}
			if err := store(option, value); err != nil {
				return nil, err
			}
		case len(arg) > 1 && arg[0] == '-':
			for position := 1; position < len(arg); position++ {
				short := arg[position : position+1]
				option, known := findShortOption(options, short)
				if !known {
					return nil, unknownOption("-" + short)
				}
				if option.Type == "string" {
					var value *string
					if position+1 < len(arg) {
						rest := arg[position+1:]
						value = &rest
					} else {
						taken, err := takeValue(option, "-"+short, &index)
						if err != nil {
							return nil, err
						}
						value = taken
					}
					if err := store(option, value); err != nil {
						return nil, err
					}
					break
				}
				if err := store(option, nil); err != nil {
					return nil, err
				}
			}
		default:
			result.positionals = append(result.positionals, arg)
		}
	}
	return result, nil
}
