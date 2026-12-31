package tsconfig

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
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

type optionSet struct {
	compilerDeclarations []*optionDeclaration
	// substituted are configDirTemplateSubstitutionOptions.
	substituted []*optionDeclaration
	// withoutBuild are the compiler options that report a misplaced root key.
	withoutBuild map[string]bool

	compilerOptions *optionDeclaration
	watchOptions    *optionDeclaration
	typeAcquisition *optionDeclaration
	extends         *optionDeclaration
	root            *optionDeclaration
}

// optionDeclarations reads options.json when the first tsconfig is parsed, not at every start of the engine.
var optionDeclarations = sync.OnceValue(func() *optionSet {
	set := &optionSet{}
	var table optionTable
	if err := json.Unmarshal(optionTableJSON, &table); err != nil {
		panic("tsconfig: invalid options.json: " + err.Error())
	}
	for _, declarations := range [][]*optionDeclaration{table.CompilerOptions, table.WatchOptions, table.TypeAcquisition, table.BuildOptions} {
		for _, declaration := range declarations {
			declaration.prepare()
		}
	}
	set.compilerDeclarations = table.CompilerOptions
	set.withoutBuild = map[string]bool{}
	for _, declaration := range table.CompilerOptions[table.CommonOptionsWithBuild:] {
		set.withoutBuild[declaration.Name] = true
	}
	for _, declaration := range table.CompilerOptions {
		if declaration.AllowConfigDirTemplateSubstitution || !declaration.IsCommandLineOnly && declaration.IsFilePath {
			set.substituted = append(set.substituted, declaration)
		}
	}
	buildOptionsByLowerName := map[string]*optionDeclaration{}
	for _, declaration := range table.BuildOptions {
		buildOptionsByLowerName[strings.ToLower(declaration.Name)] = declaration
	}
	set.compilerOptions = &optionDeclaration{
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
	set.watchOptions = &optionDeclaration{
		Name:           "watchOptions",
		Type:           "object",
		elementOptions: byName(table.WatchOptions),
		unknownKeys:    &unknownKeyMessages{declarations: table.WatchOptions, unknown: diagnosticUnknownWatchOption, didYouMean: diagnosticUnknownWatchOptionDidYou},
	}
	set.typeAcquisition = &optionDeclaration{
		Name:           "typeAcquisition",
		Type:           "object",
		elementOptions: byName(table.TypeAcquisition),
		unknownKeys:    &unknownKeyMessages{declarations: table.TypeAcquisition, unknown: diagnosticUnknownTypeAcquisition, didYouMean: diagnosticUnknownTypeAcquisitionDidYou},
	}
	set.extends = &optionDeclaration{
		Name:                    "extends",
		Type:                    "listOrElement",
		Element:                 &optionDeclaration{Name: "extends", Type: "string"},
		DisallowNullOrUndefined: true,
	}
	listOf := func(name, elementType string) *optionDeclaration {
		return &optionDeclaration{Name: name, Type: "list", Element: &optionDeclaration{Name: name, Type: elementType}}
	}
	set.root = &optionDeclaration{
		Type: "object",
		elementOptions: byName([]*optionDeclaration{
			set.compilerOptions,
			set.watchOptions,
			set.typeAcquisition,
			set.extends,
			listOf("references", "object"),
			listOf("files", "string"),
			listOf("include", "string"),
			listOf("exclude", "string"),
			{Name: "compileOnSave", Type: "boolean"},
		}),
	}
	return set
})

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
