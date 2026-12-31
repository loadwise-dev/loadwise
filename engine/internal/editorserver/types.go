package editorserver

// The parts of the Language Server Protocol the server speaks.

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type textRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type locationLink struct {
	URI   string    `json:"uri"`
	Range textRange `json:"range"`
}

type relatedInformation struct {
	Location locationLink `json:"location"`
	Message  string       `json:"message"`
}

type codeDescription struct {
	Href string `json:"href"`
}

type diagnostic struct {
	Range              textRange             `json:"range"`
	Message            string                `json:"message"`
	Severity           int                   `json:"severity,omitempty"`
	Source             string                `json:"source,omitempty"`
	Code               any                   `json:"code,omitempty"`
	Data               any                   `json:"data,omitempty"`
	CodeDescription    *codeDescription      `json:"codeDescription,omitempty"`
	RelatedInformation *[]relatedInformation `json:"relatedInformation,omitempty"`
}

const (
	severityError = iota + 1
	severityWarning
	severityInformation
	severityHint
)

type textEdit struct {
	Range   textRange `json:"range"`
	NewText string    `json:"newText"`
}

type versionedDocument struct {
	URI     string `json:"uri"`
	Version *int   `json:"version"`
}

type documentChange struct {
	Kind         string             `json:"kind,omitempty"`
	URI          string             `json:"uri,omitempty"`
	Options      *createOptions     `json:"options,omitempty"`
	TextDocument *versionedDocument `json:"textDocument,omitempty"`
	Edits        []textEdit         `json:"edits,omitempty"`
}

type createOptions struct {
	Overwrite      bool `json:"overwrite"`
	IgnoreIfExists bool `json:"ignoreIfExists"`
}

type workspaceEditValue struct {
	DocumentChanges *[]*documentChange    `json:"documentChanges,omitempty"`
	Changes         map[string][]textEdit `json:"changes,omitempty"`
}

type command struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments"`
}

type disabled struct {
	Reason string `json:"reason"`
}

type codeAction struct {
	Title       string              `json:"title"`
	Kind        string              `json:"kind"`
	Diagnostics []diagnostic        `json:"diagnostics,omitempty"`
	IsPreferred *bool               `json:"isPreferred,omitempty"`
	Command     *command            `json:"command,omitempty"`
	Edit        *workspaceEditValue `json:"edit,omitempty"`
	Disabled    *disabled           `json:"disabled,omitempty"`
}

type codeLens struct {
	Range   textRange `json:"range"`
	Command *command  `json:"command,omitempty"`
}

type markup struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type inlayHint struct {
	Position     position `json:"position"`
	Label        string   `json:"label"`
	PaddingLeft  bool     `json:"paddingLeft"`
	PaddingRight bool     `json:"paddingRight"`
	Tooltip      markup   `json:"tooltip"`
}
