package ruledata

import (
	"encoding/json"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// Example is one fix example; an empty field is absent.
type Example struct {
	Language string `json:"language"`
	Code     string `json:"code"`
	Before   string `json:"before"`
	Note     string `json:"note"`
	Inline   string `json:"inline"`
	Review   string `json:"review"`
}

type markupChange struct {
	Before string `json:"before"`
	Code   string `json:"code"`
}

type noteText struct {
	Code string `json:"code"`
	Note string `json:"note"`
}

type performanceData struct {
	Examples         map[string][]string `json:"examples"`
	Polyglot         map[string][]string `json:"polyglot"`
	OrmBatchReads    map[string]string   `json:"ormBatchReads"`
	PrismaWrites     map[string][]string `json:"prismaWrites"`
	MongooseExamples map[string]Example  `json:"mongooseIndexExamples"`
	Standalone       map[string]Example  `json:"standalone"`
	Templates        struct {
		FileSystem struct {
			Exists            []string          `json:"exists"`
			CommonArguments   map[string]string `json:"commonArguments"`
			ResultMethods     []string          `json:"resultMethods"`
			Common            []string          `json:"common"`
			Glob              []string          `json:"glob"`
			MkdtempDisposable []string          `json:"mkdtempDisposable"`
			Fallback          []string          `json:"fallback"`
		} `json:"fileSystem"`
		OrmQueryInLoop struct {
			Note   string `json:"note"`
			Inline string `json:"inline"`
		} `json:"ormQueryInLoop"`
		OrmCount map[string][]string `json:"ormCount"`
		Pool     struct {
			Note    string            `json:"note"`
			Clients map[string]string `json:"clients"`
		} `json:"pool"`
		TypeormExistence struct {
			Exists   string `json:"exists"`
			ExistsBy string `json:"existsBy"`
			Note     string `json:"note"`
		} `json:"typeormExistence"`
		TypeormWideProjection struct {
			Code           string `json:"code"`
			DefaultSelect  string `json:"defaultSelect"`
			Inline         string `json:"inline"`
			SelectedInline string `json:"selectedInline"`
			Note           string `json:"note"`
		} `json:"typeormWideProjection"`
		TypeormTransaction Example  `json:"typeormTransaction"`
		NumericSort        noteText `json:"numericSort"`
		PromiseCombinator  struct {
			Code       string `json:"code"`
			All        string `json:"all"`
			AllSettled string `json:"allSettled"`
		} `json:"promiseCombinator"`
		RebuildLookup struct {
			Set  string `json:"set"`
			Map  string `json:"map"`
			Note string `json:"note"`
		} `json:"rebuildLookup"`
	} `json:"templates"`
}

type reliabilityData struct {
	Examples map[string]Example `json:"examples"`
	Polyglot map[string]Example `json:"polyglot"`
}

type securityData struct {
	Examples map[string][]string `json:"examples"`
	Polyglot map[string]Example  `json:"polyglot"`
}

type accessibilityData map[string]struct {
	JSX  markupChange `json:"jsx"`
	HTML markupChange `json:"html"`
	Note string       `json:"note"`
}

type maintainabilityData struct {
	Editor map[string]struct {
		Note string            `json:"note"`
		Code map[string]string `json:"code"`
	} `json:"editor"`
	FilePlacement struct {
		Policy   noteText `json:"policy"`
		Fallback noteText `json:"fallback"`
	} `json:"filePlacement"`
	// Report holds the before and after of each rule's report example, raw because a report copies their order.
	Report map[string]json.RawMessage `json:"report"`
}

var (
	performanceTables     = lazy[performanceData]("examples/performance.json")
	reliabilityTables     = lazy[reliabilityData]("examples/reliability.json")
	securityTables        = lazy[securityData]("examples/security.json")
	accessibilityLoad     = lazy[accessibilityData]("examples/accessibility.json")
	maintainabilityTables = lazy[maintainabilityData]("examples/maintainability.json")
)

func accessibilityTables() accessibilityData { return *accessibilityLoad() }

// ormOwners is the order ormBatchReads is written in, which the prefix match of a message follows.
func ormOwners() []string {
	parsed, err := jsv.Parse(string(Raw("examples/performance.json")))
	if err != nil {
		panic("ruledata: examples/performance.json: " + err.Error())
	}
	return slices.Clone(parsed.(*jsv.Object).Get("ormBatchReads").(*jsv.Object).Keys())
}

// ReportExamples is each maintainability rule's report example.
func ReportExamples() map[string]json.RawMessage { return maintainabilityTables().Report }
