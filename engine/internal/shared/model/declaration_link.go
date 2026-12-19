// Port of lib/performance/types/declaration-link.ts.
package model

// DeclarationLink is a link from an index finding to the model, entity or table declaration it concerns.
type DeclarationLink struct {
	File    string
	Line    int
	Column  int
	Message string
}
