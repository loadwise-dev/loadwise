package tsconfig

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// options.json is TypeScript's option declarations, written by optiontable.mjs.
//
//go:embed options.json
var optionTableJSON []byte

// optionDeclaration is a CommandLineOption. Type is "boolean", "string", "number", "object", "list",
// "listOrElement" or "enum", whose keys map to values in declaration order.
type optionDeclaration struct {
	Name                               string             `json:"name"`
	Type                               string             `json:"type"`
	Values                             [][2]any           `json:"values"`
	DeprecatedKeys                     []string           `json:"deprecatedKeys"`
	IsFilePath                         bool               `json:"isFilePath"`
	IsCommandLineOnly                  bool               `json:"isCommandLineOnly"`
	ListPreserveFalsyValues            bool               `json:"listPreserveFalsyValues"`
	DisallowNullOrUndefined            bool               `json:"disallowNullOrUndefined"`
	AllowConfigDirTemplateSubstitution bool               `json:"allowConfigDirTemplateSubstitution"`
	ExtraValidation                    bool               `json:"extraValidation"`
	Element                            *optionDeclaration `json:"element"`
	elementOptions                     map[string]*optionDeclaration
	unknownKeys                        *unknownKeyMessages
	enum                               map[string]any
}

type optionTable struct {
	TypeScript             string               `json:"typescript"`
	CommonOptionsWithBuild int                  `json:"commonOptionsWithBuild"`
	CompilerOptions        []*optionDeclaration `json:"compilerOptions"`
	WatchOptions           []*optionDeclaration `json:"watchOptions"`
	TypeAcquisition        []*optionDeclaration `json:"typeAcquisition"`
	BuildOptions           []*optionDeclaration `json:"buildOptions"`
}

// unknownKeyMessages is TypeScript's DidYouMeanOptionsDiagnostics.
type unknownKeyMessages struct {
	declarations  []*optionDeclaration
	unknown       *message
	didYouMean    *message
	alternateMode map[string]*optionDeclaration
}

var (
	compilerOptionDeclarations []*optionDeclaration
	// substitutedOptions are configDirTemplateSubstitutionOptions.
	substitutedOptions []*optionDeclaration
	// commandOptionsWithoutBuild are the compiler options that report a misplaced root key.
	commandOptionsWithoutBuild map[string]bool

	compilerOptionsDeclaration *optionDeclaration
	watchOptionsDeclaration    *optionDeclaration
	typeAcquisitionDeclaration *optionDeclaration
	extendsDeclaration         *optionDeclaration
	rootOptions                *optionDeclaration
)

func init() {
	var table optionTable
	if err := json.Unmarshal(optionTableJSON, &table); err != nil {
		panic("tsconfig: invalid options.json: " + err.Error())
	}
	for _, declarations := range [][]*optionDeclaration{table.CompilerOptions, table.WatchOptions, table.TypeAcquisition, table.BuildOptions} {
		for _, declaration := range declarations {
			declaration.prepare()
		}
	}
	compilerOptionDeclarations = table.CompilerOptions
	commandOptionsWithoutBuild = map[string]bool{}
	for _, declaration := range table.CompilerOptions[table.CommonOptionsWithBuild:] {
		commandOptionsWithoutBuild[declaration.Name] = true
	}
	for _, declaration := range table.CompilerOptions {
		if declaration.AllowConfigDirTemplateSubstitution || !declaration.IsCommandLineOnly && declaration.IsFilePath {
			substitutedOptions = append(substitutedOptions, declaration)
		}
	}
	buildOptionsByLowerName := map[string]*optionDeclaration{}
	for _, declaration := range table.BuildOptions {
		buildOptionsByLowerName[strings.ToLower(declaration.Name)] = declaration
	}
	compilerOptionsDeclaration = &optionDeclaration{
		Name:           "compilerOptions",
		Type:           "object",
		elementOptions: byName(table.CompilerOptions),
		unknownKeys: &unknownKeyMessages{
			declarations:  table.CompilerOptions,
			unknown:       diagnosticUnknownCompilerOption,
			didYouMean:    diagnosticUnknownCompilerOptionDidYou,
			alternateMode: buildOptionsByLowerName,
		},
	}
	watchOptionsDeclaration = &optionDeclaration{
		Name:           "watchOptions",
		Type:           "object",
		elementOptions: byName(table.WatchOptions),
		unknownKeys:    &unknownKeyMessages{declarations: table.WatchOptions, unknown: diagnosticUnknownWatchOption, didYouMean: diagnosticUnknownWatchOptionDidYou},
	}
	typeAcquisitionDeclaration = &optionDeclaration{
		Name:           "typeAcquisition",
		Type:           "object",
		elementOptions: byName(table.TypeAcquisition),
		unknownKeys:    &unknownKeyMessages{declarations: table.TypeAcquisition, unknown: diagnosticUnknownTypeAcquisition, didYouMean: diagnosticUnknownTypeAcquisitionDidYou},
	}
	extendsDeclaration = &optionDeclaration{
		Name:                    "extends",
		Type:                    "listOrElement",
		Element:                 &optionDeclaration{Name: "extends", Type: "string"},
		DisallowNullOrUndefined: true,
	}
	listOf := func(name, elementType string) *optionDeclaration {
		return &optionDeclaration{Name: name, Type: "list", Element: &optionDeclaration{Name: name, Type: elementType}}
	}
	rootOptions = &optionDeclaration{
		Type: "object",
		elementOptions: byName([]*optionDeclaration{
			compilerOptionsDeclaration,
			watchOptionsDeclaration,
			typeAcquisitionDeclaration,
			extendsDeclaration,
			listOf("references", "object"),
			listOf("files", "string"),
			listOf("include", "string"),
			listOf("exclude", "string"),
			{Name: "compileOnSave", Type: "boolean"},
		}),
	}
}

func (declaration *optionDeclaration) prepare() {
	if declaration.Type == "enum" {
		declaration.enum = make(map[string]any, len(declaration.Values))
		for _, entry := range declaration.Values {
			declaration.enum[entry[0].(string)] = entry[1]
		}
	}
	if declaration.Element != nil {
		declaration.Element.prepare()
	}
}

// byName is commandLineOptionsToMap: exact names, the last declaration of a name wins.
func byName(declarations []*optionDeclaration) map[string]*optionDeclaration {
	result := make(map[string]*optionDeclaration, len(declarations))
	for _, declaration := range declarations {
		result[declaration.Name] = declaration
	}
	return result
}

// valueTypeString is getCompilerOptionValueTypeString.
func (declaration *optionDeclaration) valueTypeString() string {
	switch declaration.Type {
	case "listOrElement":
		return declaration.Element.valueTypeString() + " or Array"
	case "list":
		return "Array"
	case "enum":
		return "string"
	}
	return declaration.Type
}

// expectedTypeOf is the typeof a value of a non-list option must have.
func (declaration *optionDeclaration) expectedTypeOf() string {
	if declaration.Type == "enum" {
		return "string"
	}
	return declaration.Type
}
