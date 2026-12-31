package tsconfig

import (
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// ownConfig is what parseOwnConfigOfJsonSourceFile returns for one config file.
type ownConfig struct {
	raw     *Object
	options *Object
	// extends holds the resolved base configs; extendsSet is false when the config names none.
	extends    []string
	extendsSet bool
}

// configConverter is the jsonConversionNotifier TypeScript uses while turning a config source file into its raw
// JSON and compiler options.
type configConverter struct {
	parse               *parser
	file                *sourceFile
	basePath            string
	configFileName      string
	options             *Object
	watchOptions        *Object
	result              ownConfig
	rootCompilerOptions []*jsonNode
	// silent converts without the notifier, as convertToObject does.
	silent bool
}

// parseOwnConfig is parseOwnConfigOfJsonSourceFile.
func (parse *parser) parseOwnConfig(file *sourceFile, basePath, configFileName string) ownConfig {
	converter := &configConverter{
		parse:          parse,
		file:           file,
		basePath:       basePath,
		configFileName: configFileName,
		options:        defaultCompilerOptions(configFileName),
	}
	raw := converter.convertConfigFileToObject()
	if len(converter.rootCompilerOptions) > 0 && raw != nil {
		if value, ok := raw.Get("compilerOptions"); !ok || value == Undefined {
			name := converter.rootCompilerOptions[0]
			parse.errors = append(parse.errors, nodeDiagnostic(file, name, diagnosticInsideCompilerOptions, name.text))
		}
	}
	converter.result.raw = raw
	converter.result.options = converter.options
	return converter.result
}

// defaultCompilerOptions is getDefaultCompilerOptions.
func defaultCompilerOptions(configFileName string) *Object {
	options := NewObject()
	if configFileName != "" && tspath.GetBaseFileName(configFileName) == "jsconfig.json" {
		options.Set("allowJs", true)
		options.Set("maxNodeModuleJsDepth", float64(2))
		options.Set("allowSyntheticDefaultImports", true)
		options.Set("skipLibCheck", true)
		options.Set("noEmit", true)
	}
	return options
}

func (converter *configConverter) addError(diagnostic *Diagnostic) {
	converter.parse.errors = append(converter.parse.errors, diagnostic)
}

// convertConfigFileToObject converts the root expression, which must be an object.
func (converter *configConverter) convertConfigFileToObject() *Object {
	root := converter.file.root
	if root == nil {
		return NewObject()
	}
	if root.kind != kindObject {
		name := "tsconfig.json"
		if tspath.GetBaseFileName(converter.file.fileName) == "jsconfig.json" {
			name = "jsconfig.json"
		}
		converter.addError(nodeDiagnostic(converter.file, root, diagnosticRootMustBeObject, name))
		if root.kind == kindArray {
			if index := slices.IndexFunc(root.elements, isObjectNode); index >= 0 {
				return converter.convertObject(root.elements[index], optionDeclarations().root)
			}
		}
		return NewObject()
	}
	return converter.convertObject(root, optionDeclarations().root)
}

func isObjectNode(node *jsonNode) bool { return node.kind == kindObject }

// convertConfigFileToObjectWithoutOptions is convertToObject: the raw JSON of a config in an extends cycle.
func (converter *configConverter) convertConfigFileToObjectWithoutOptions() *Object {
	converter.silent = true
	if converter.file.root == nil {
		return NewObject()
	}
	if object, ok := converter.convertValue(converter.file.root, nil).(*Object); ok {
		return object
	}
	return NewObject()
}

func (converter *configConverter) convertObject(node *jsonNode, objectOption *optionDeclaration) *Object {
	result := NewObject()
	for _, property := range node.properties {
		if property.notAssignment {
			converter.addError(newFileDiagnostic(converter.file, property.start, property.end-property.start, diagnosticPropertyAssignmentExpected))
			continue
		}
		if property.question != nil {
			converter.addError(nodeDiagnostic(converter.file, property.question, diagnosticModifierOnlyInTypeScript, "?"))
		}
		if property.name != nil && !(property.name.kind == kindString && property.name.doubleQuoted) {
			converter.addError(nodeDiagnostic(converter.file, property.name, diagnosticDoubleQuotesExpected))
		}
		keyText, hasKey := property.propertyName()
		var option *optionDeclaration
		if keyText != "" && objectOption != nil {
			option = objectOption.elementOptions[keyText]
		}
		value := converter.convertValue(property.value, option)
		if hasKey {
			result.Set(keyText, value)
			if !converter.silent {
				converter.onPropertySet(keyText, value, property, objectOption, option)
			}
		}
	}
	return result
}

func (converter *configConverter) convertValue(node *jsonNode, option *optionDeclaration) any {
	if node == nil {
		return Undefined
	}
	switch node.kind {
	case kindTrue:
		return true
	case kindFalse:
		return false
	case kindNull:
		return nil
	case kindString:
		if !node.doubleQuoted {
			converter.addError(nodeDiagnostic(converter.file, node, diagnosticDoubleQuotesExpected))
		}
		return node.text
	case kindNumber:
		return node.number
	case kindObject:
		return converter.convertObject(node, option)
	case kindArray:
		var element *optionDeclaration
		if option != nil {
			element = option.Element
		}
		values := make([]any, 0, len(node.elements))
		for _, child := range node.elements {
			if value := converter.convertValue(child, element); value != Undefined {
				values = append(values, value)
			}
		}
		return values
	}
	if option != nil {
		converter.addError(nodeDiagnostic(converter.file, node, diagnosticRequiresType, option.Name, option.valueTypeString()))
	} else {
		converter.addError(nodeDiagnostic(converter.file, node, diagnosticPropertyValueKinds))
	}
	return Undefined
}

func (converter *configConverter) onPropertySet(keyText string, value any, property *jsonProperty, parentOption, option *optionDeclaration) {
	if option != nil && option != optionDeclarations().extends {
		value = converter.parse.convertJSONOption(option, value, converter.sourceOf(property))
	}
	if parentOption != nil && parentOption.Name != "" {
		if option != nil {
			switch parentOption {
			case optionDeclarations().compilerOptions:
				converter.options.Set(option.Name, value)
			case optionDeclarations().watchOptions:
				if converter.watchOptions == nil {
					converter.watchOptions = NewObject()
				}
				converter.watchOptions.Set(option.Name, value)
			}
		} else if keyText != "" && parentOption.unknownKeys != nil {
			diagnostic := createUnknownOptionError(keyText, parentOption.unknownKeys, property.name, converter.file)
			if diagnostic.Code == diagnosticUnknownCompilerOption.code || diagnostic.Code == diagnosticUnknownCompilerOptionDidYou.code {
				converter.parse.ignoreOption(diagnostic)
			} else {
				converter.addError(diagnostic)
			}
		}
		return
	}
	if parentOption != optionDeclarations().root {
		return
	}
	if option == optionDeclarations().extends {
		converter.result.extends, converter.result.extendsSet = converter.parse.extendsConfigPaths(value, converter.configFileName, converter.sourceOf(property))
		return
	}
	if option == nil {
		if keyText == "excludes" {
			converter.addError(nodeDiagnostic(converter.file, property.name, diagnosticExcludesDidYouMeanExclude))
		}
		if optionDeclarations().withoutBuild[keyText] {
			converter.rootCompilerOptions = append(converter.rootCompilerOptions, property.name)
		}
	}
}

// optionSource is where a value being converted was written.
type optionSource struct {
	basePath  string
	property  *jsonProperty
	valueNode *jsonNode
	file      *sourceFile
}

// elementNode is the node of one element of an array value.
func (source optionSource) elementNode(index int) *jsonNode {
	if source.valueNode != nil && source.valueNode.kind == kindArray && index < len(source.valueNode.elements) {
		return source.valueNode.elements[index]
	}
	return nil
}

// sourceOf is the source of a property's own value.
func (converter *configConverter) sourceOf(property *jsonProperty) optionSource {
	return optionSource{basePath: converter.basePath, property: property, valueNode: property.value, file: converter.file}
}

// createUnknownOptionError reports an unknown key of compilerOptions, watchOptions or typeAcquisition.
func createUnknownOptionError(name string, messages *unknownKeyMessages, node *jsonNode, file *sourceFile) *Diagnostic {
	if messages.alternateMode != nil {
		if other := messages.alternateMode[strings.ToLower(name)]; other != nil {
			if other.Name == "build" {
				return nodeDiagnostic(file, node, diagnosticBuildFirst, name)
			}
			return nodeDiagnostic(file, node, diagnosticOnlyWithBuild, name)
		}
	}
	if suggestion := spellingSuggestion(name, messages.declarations); suggestion != "" {
		return nodeDiagnostic(file, node, messages.didYouMean, name, suggestion)
	}
	return nodeDiagnostic(file, node, messages.unknown, name)
}

// convertJSONOption is convertJsonOption: it validates a value against its declaration, maps enum names to
// their values and makes file paths absolute.
func (parse *parser) convertJSONOption(option *optionDeclaration, value any, source optionSource) any {
	if option.IsCommandLineOnly {
		var name *jsonNode
		if source.property != nil {
			name = source.property.name
		}
		parse.ignoreOption(nodeDiagnostic(source.file, name, diagnosticCommandLineOnly, option.Name))
		return Undefined
	}
	if !isCompilerOptionsValue(option, value) {
		parse.errors = append(parse.errors, nodeDiagnostic(source.file, source.valueNode, diagnosticRequiresType, option.Name, option.valueTypeString()))
		return Undefined
	}
	values, isArray := value.([]any)
	switch {
	case option.Type == "list" && isArray:
		return parse.convertListOption(option, values, source)
	case option.Type == "listOrElement":
		if isArray {
			return parse.convertListOption(option, values, source)
		}
		return parse.convertJSONOption(option.Element, value, source)
	case option.Type == "enum":
		return parse.convertEnumOption(option, value, source.valueNode, source.file)
	}
	if value == nil || value == Undefined {
		return Undefined
	}
	if option.IsFilePath {
		path := tspath.NormalizeSlashes(value.(string))
		if !startsWithConfigDirTemplate(path) {
			path = tspath.GetNormalizedAbsolutePath(path, source.basePath)
		}
		if path == "" {
			path = "."
		}
		return path
	}
	return value
}

func (parse *parser) convertListOption(option *optionDeclaration, values []any, source optionSource) any {
	result := make([]any, 0, len(values))
	ignoredBefore := len(parse.ignored)
	for index, element := range values {
		elementSource := source
		elementSource.valueNode = source.elementNode(index)
		converted := parse.convertJSONOption(option.Element, element, elementSource)
		if option.ListPreserveFalsyValues || jsTruthy(converted) {
			result = append(result, converted)
		}
	}
	// An empty lib would load no libraries at all, so one that lost every entry is left unset.
	if len(result) == 0 && len(parse.ignored) > ignoredBefore {
		return Undefined
	}
	return result
}

func (parse *parser) convertEnumOption(option *optionDeclaration, value any, valueNode *jsonNode, file *sourceFile) any {
	text, ok := value.(string)
	if !ok {
		return Undefined
	}
	if converted, found := option.enum[strings.ToLower(text)]; found {
		return converted
	}
	if isCompilerOption(option.Name) {
		return parse.substituteValue(option, text, valueNode, file)
	}
	deprecated := map[string]bool{}
	for _, key := range option.DeprecatedKeys {
		deprecated[key] = true
	}
	names := make([]string, 0, len(option.Values))
	for _, entry := range option.Values {
		if key := entry[0].(string); !deprecated[key] {
			names = append(names, "'"+key+"'")
		}
	}
	parse.errors = append(parse.errors, nodeDiagnostic(file, valueNode, diagnosticArgumentMustBe, "--"+option.Name, strings.Join(names, ", ")))
	return Undefined
}

// isCompilerOptionsValue checks the JavaScript type of a value against its declaration.
func isCompilerOptionsValue(option *optionDeclaration, value any) bool {
	if option == nil {
		return false
	}
	if value == nil || value == Undefined {
		return !option.DisallowNullOrUndefined
	}
	_, isArray := value.([]any)
	switch option.Type {
	case "list":
		return isArray
	case "listOrElement":
		return isArray || isCompilerOptionsValue(option.Element, value)
	}
	return jsTypeOf(value) == option.expectedTypeOf()
}

const configDirTemplate = "${configDir}"

// startsWithConfigDirTemplate matches `${configDir}` ignoring case, as TypeScript does.
func startsWithConfigDirTemplate(value string) bool {
	return len(value) >= len(configDirTemplate) && strings.EqualFold(value[:len(configDirTemplate)], configDirTemplate)
}

// spellingSuggestion is getSpellingSuggestion over option names.
func spellingSuggestion(name string, declarations []*optionDeclaration) string {
	nameUnits := []rune(name)
	maximumLengthDifference := max(2, int(math.Floor(float64(len(nameUnits))*0.34)))
	bestDistance := math.Floor(float64(len(nameUnits))*0.4) + 1
	best := ""
	for _, declaration := range declarations {
		candidate := []rune(declaration.Name)
		if declaration.Name == "" || absInt(len(candidate)-len(nameUnits)) > maximumLengthDifference {
			continue
		}
		if declaration.Name == name {
			continue
		}
		if len(candidate) < 3 && strings.ToLower(declaration.Name) != strings.ToLower(name) {
			continue
		}
		distance, ok := levenshteinWithMax(nameUnits, candidate, bestDistance-0.1)
		if !ok {
			continue
		}
		bestDistance = distance
		best = declaration.Name
	}
	return best
}

func levenshteinWithMax(first, second []rune, maximum float64) (float64, bool) {
	previous := make([]float64, len(second)+1)
	current := make([]float64, len(second)+1)
	big := maximum + 0.01
	for index := range previous {
		previous[index] = float64(index)
	}
	for i := 1; i <= len(first); i++ {
		char := first[i-1]
		minJ := 1
		if float64(i) > maximum {
			minJ = int(math.Ceil(float64(i) - maximum))
		}
		maxJ := len(second)
		if float64(len(second)) > maximum+float64(i) {
			maxJ = int(math.Floor(maximum + float64(i)))
		}
		current[0] = float64(i)
		columnMinimum := float64(i)
		for j := 1; j < minJ; j++ {
			current[j] = big
		}
		for j := minJ; j <= maxJ; j++ {
			substitution := previous[j-1] + 2
			if strings.ToLower(string(first[i-1])) == strings.ToLower(string(second[j-1])) {
				substitution = previous[j-1] + 0.1
			}
			distance := previous[j-1]
			if char != second[j-1] {
				distance = math.Min(math.Min(previous[j]+1, current[j-1]+1), substitution)
			}
			current[j] = distance
			columnMinimum = math.Min(columnMinimum, distance)
		}
		for j := maxJ + 1; j <= len(second); j++ {
			current[j] = big
		}
		if columnMinimum > maximum {
			return 0, false
		}
		previous, current = current, previous
	}
	result := previous[len(second)]
	if result > maximum {
		return 0, false
	}
	return result, true
}
