// Port of lib/accessibility/template-elements.ts.
// The public surface of the template element parser: the markup factories the accessibility and security rules call,
// the errors they handle, the tag tables they read and the position helper the line-based rules need. The tokenizer
// itself lives in template-parser.ts.
//
// The re-exports of the TypeScript file keep their Go names where they are declared: TemplateBraceBudgetError
// (template_braces.go), TemplateNestingLimitError (template_element_model.go), LineStartOffsets
// (template_source.go), TemplateDocument, MappedAngularDocument, VueBlockDocument (template_parser.go) and
// VoidElements (template_tag_tables.go).
package template
