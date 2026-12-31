package syntaxops

// ReadTsconfig reads a config for a watching process: the source files the config lists (nil when it cannot be read)
// and the configs it extends.
func ReadTsconfig(config string) (files, extendedFiles []string, err error) {
	answer, err := tsconfig(tsconfigInput{Config: config})
	if err != nil {
		return nil, nil, err
	}
	result := answer.(tsconfigResult)
	return result.Files, result.ExtendedFiles, nil
}
