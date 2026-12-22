package tsconfig

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// parsedConfig is what parseConfig returns; options is nil for a config in an extends cycle.
type parsedConfig struct {
	raw     *Object
	options *Object
}

// parseConfig is TypeScript's parseConfig: the config's own options over those of the configs it extends.
func (parse *parser) parseConfig(file *sourceFile, basePath, configFileName string, resolutionStack []string) parsedConfig {
	basePath = tspath.NormalizeSlashes(basePath)
	resolvedPath := tspath.GetNormalizedAbsolutePath(configFileName, basePath)
	if slices.Contains(resolutionStack, resolvedPath) {
		parse.errors = append(parse.errors, newCompilerDiagnostic(diagnosticCircularity, strings.Join(append(slices.Clone(resolutionStack), resolvedPath), " -> ")))
		converter := &configConverter{parse: parse, file: file}
		return parsedConfig{raw: converter.convertConfigFileToObjectWithoutOptions()}
	}
	own := parse.parseOwnConfig(file, basePath, configFileName)
	if paths, _ := own.options.Get("paths"); jsTruthy(paths) {
		own.options.Set("pathsBasePath", basePath)
	}
	if !own.extendsSet {
		return parsedConfig{raw: own.raw, options: own.options}
	}
	resolutionStack = append(slices.Clone(resolutionStack), resolvedPath)
	result := struct {
		include, exclude, files []any
		options                 *Object
	}{options: NewObject()}
	for _, extendedConfigPath := range own.extends {
		extended := parse.extendedConfig(extendedConfigPath, resolutionStack)
		if extended == nil || extended.options == nil {
			continue
		}
		relativeDifference := ""
		inherit := func(key string) []any {
			if value, _ := own.raw.Get(key); jsTruthy(value) {
				return nil
			}
			value, _ := extended.raw.Get(key)
			values, isArray := value.([]any)
			if !jsTruthy(value) || !isArray {
				return nil
			}
			mapped := make([]any, len(values))
			for index, element := range values {
				path, isString := element.(string)
				if !isString || startsWithConfigDirTemplate(path) || tspath.IsRootedDiskPath(path) {
					mapped[index] = element
					continue
				}
				if relativeDifference == "" {
					relativeDifference = tspath.ConvertToRelativePath(tspath.GetDirectoryPath(extendedConfigPath), tspath.ComparePathsOptions{
						UseCaseSensitiveFileNames: parse.caseSensitive,
						CurrentDirectory:          basePath,
					})
				}
				mapped[index] = tspath.CombinePaths(relativeDifference, path)
			}
			return mapped
		}
		if values := inherit("include"); values != nil {
			result.include = values
		}
		if values := inherit("exclude"); values != nil {
			result.exclude = values
		}
		if values := inherit("files"); values != nil {
			result.files = values
		}
		result.options.assign(extended.options)
	}
	if result.include != nil {
		own.raw.Set("include", result.include)
	}
	if result.exclude != nil {
		own.raw.Set("exclude", result.exclude)
	}
	if result.files != nil {
		own.raw.Set("files", result.files)
	}
	return parsedConfig{raw: own.raw, options: result.options.assign(own.options)}
}

// extendedConfig is getExtendedConfig: it reads and parses a base config, reporting why it cannot.
func (parse *parser) extendedConfig(path string, resolutionStack []string) *parsedConfig {
	text, ok := parse.host.ReadFile(path)
	if !ok {
		// A base that does not exist is a missing one, not a broken one.
		if parse.host.FileExists(path) {
			parse.errors = append(parse.errors, unreadableDiagnostic(path))
		} else {
			parse.errors = append(parse.errors, newCompilerDiagnostic(diagnosticCannotReadFile, path))
		}
		return nil
	}
	file := parseJSONText(path, text)
	if len(file.diagnostics) > 0 {
		parse.errors = append(parse.errors, file.diagnostics...)
		return nil
	}
	parsed := parse.parseConfig(file, tspath.GetDirectoryPath(path), tspath.GetBaseFileName(path), resolutionStack)
	return &parsed
}

// extendsConfigPaths is getExtendsConfigPathOrArray. set is false when the value names no base config, which an
// array never does.
func (parse *parser) extendsConfigPaths(value any, basePath, configFileName string, property *jsonProperty, valueNode *jsonNode, file *sourceFile) ([]string, bool) {
	newBase := basePath
	if configFileName != "" {
		newBase = tspath.GetDirectoryPath(tspath.GetNormalizedAbsolutePath(configFileName, basePath))
	}
	switch typed := value.(type) {
	case string:
		path := parse.extendsConfigPath(typed, newBase, valueNode, file)
		return []string{path}, path != ""
	case []any:
		paths := []string{}
		for index, element := range typed {
			var elementNode *jsonNode
			if valueNode != nil && valueNode.kind == kindArray && index < len(valueNode.elements) {
				elementNode = valueNode.elements[index]
			}
			if text, isString := element.(string); isString {
				if path := parse.extendsConfigPath(text, newBase, elementNode, file); path != "" {
					paths = append(paths, path)
				}
			} else {
				parse.convertJSONOption(extendsDeclaration.Element, value, basePath, property, elementNode, file)
			}
		}
		return paths, true
	}
	parse.convertJSONOption(extendsDeclaration, value, basePath, property, valueNode, file)
	return nil, false
}

// extendsConfigPath is getExtendsConfigPath: a relative or rooted path, else a package resolved from
// node_modules.
func (parse *parser) extendsConfigPath(extendedConfig, basePath string, valueNode *jsonNode, file *sourceFile) string {
	extendedConfig = tspath.NormalizeSlashes(extendedConfig)
	if tspath.IsRootedDiskPath(extendedConfig) || strings.HasPrefix(extendedConfig, "./") || strings.HasPrefix(extendedConfig, "../") {
		path := tspath.GetNormalizedAbsolutePath(extendedConfig, basePath)
		if !parse.host.FileExists(path) && !strings.HasSuffix(path, ".json") {
			path += ".json"
			if !parse.host.FileExists(path) {
				parse.errors = append(parse.errors, nodeDiagnostic(file, valueNode, diagnosticFileNotFound, extendedConfig))
				return ""
			}
		}
		return path
	}
	if resolved := resolveConfigPackage(extendedConfig, tspath.CombinePaths(basePath, "tsconfig.json"), parse.host); resolved != "" {
		return resolved
	}
	if extendedConfig == "" {
		parse.errors = append(parse.errors, nodeDiagnostic(file, valueNode, diagnosticEmptyString, "extends"))
	} else {
		parse.errors = append(parse.errors, nodeDiagnostic(file, valueNode, diagnosticFileNotFound, extendedConfig))
	}
	return ""
}
