// Port of node_modules/yaml/dist/compose/composer.js (npm yaml 2.9.1).
package yamlkit

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// parsePrelude is `parsePrelude(prelude)`.
func parsePrelude(prelude []string) struct {
	comment        string
	afterEmptyLine bool
} {
	var comment strings.Builder
	atComment := false
	afterEmptyLine := false
	for index := 0; index < len(prelude); index++ {
		source := prelude[index]
		first := byte(0)
		if source != "" {
			first = source[0]
		}
		switch first {
		case '#':
			if comment.Len() > 0 {
				comment.WriteByte('\n')
				if afterEmptyLine {
					comment.WriteByte('\n')
				}
			}
			body := source[1:]
			if body == "" {
				body = " "
			}
			comment.WriteString(body)
			atComment = true
			afterEmptyLine = false
		case '%':
			if !(index+1 < len(prelude) && prelude[index+1] != "" && prelude[index+1][0] == '#') {
				index++
			}
			atComment = false
		default:
			// This may be wrong after doc-end, but in that case it doesn't matter
			if !atComment {
				afterEmptyLine = true
			}
			atComment = false
		}
	}
	return struct {
		comment        string
		afterEmptyLine bool
	}{comment.String(), afterEmptyLine}
}

// composer composes a stream of CST nodes into a stream of Documents.
type composer struct {
	doc          *Document
	atDirectives bool
	prelude      []string
	errors       []*YAMLError
	warnings     []*YAMLError
	directives   *Directives
	options      *Options
	onError      errorHandler
}

func newComposer(options *Options) *composer {
	instance := &composer{options: options}
	instance.directives = NewDirectives(options.withDefaultVersion())
	instance.onError = func(pos [2]int, code ErrorCode, message string, warning bool) {
		if warning {
			instance.warnings = append(instance.warnings, newWarning(pos, code, message))
		} else {
			instance.errors = append(instance.errors, newParseError(pos, code, message))
		}
	}
	return instance
}

func (instance *composer) decorate(doc *Document, afterDoc bool) {
	prelude := parsePrelude(instance.prelude)
	comment := prelude.comment
	if comment != "" {
		contents := doc.Contents
		switch {
		case afterDoc:
			doc.Comment = appendComment(doc.Comment, comment)
		case prelude.afterEmptyLine || doc.Directives.DocStart || contents == nil:
			doc.CommentBefore = comment
		case IsCollection(contents) && !contents.(Collection).IsFlow() && contents.(Collection).ItemCount() > 0:
			var first Node
			switch typed := contents.(type) {
			case *Map:
				first = typed.Items[0].Key
			case *Seq:
				switch item := typed.Items[0].(type) {
				case *Pair:
					first = item.Key
				case Node:
					first = item
				}
			}
			if first != nil {
				base := first.Base()
				base.CommentBefore = appendCommentFirst(comment, base.CommentBefore)
			} else {
				base := contents.Base()
				base.CommentBefore = appendCommentFirst(comment, base.CommentBefore)
			}
		default:
			base := contents.Base()
			base.CommentBefore = appendCommentFirst(comment, base.CommentBefore)
		}
	}
	if afterDoc {
		doc.Errors = append(doc.Errors, instance.errors...)
		doc.Warnings = append(doc.Warnings, instance.warnings...)
	} else {
		doc.Errors = instance.errors
		doc.Warnings = instance.warnings
	}
	instance.prelude = nil
	instance.errors = nil
	instance.warnings = nil
}

// appendCommentFirst is "`${comment}\n${existing}`, or comment alone when there is none".
func appendCommentFirst(comment string, existing string) string {
	if existing != "" {
		return comment + "\n" + existing
	}
	return comment
}

// compose composes tokens into documents. With forceDoc, a stream with no document still yields a final document
// that holds any comments and directives; endOffset (-1 when not set) is the document range end.
func (instance *composer) compose(tokens []*Token, forceDoc bool, endOffset int) []*Document {
	var docs []*Document
	for _, token := range tokens {
		docs = instance.next(token, docs)
	}
	return instance.end(forceDoc, endOffset, docs)
}

func (instance *composer) next(token *Token, docs []*Document) []*Document {
	switch token.Type {
	case TypeDirective:
		instance.directives.add(token.Source, func(offset int, message string, warning bool) {
			pos := tokenPos(token)
			pos[0] += offset
			instance.onError(pos, CodeBadDirective, message, warning)
		})
		instance.prelude = append(instance.prelude, token.Source)
		instance.atDirectives = true
	case TypeDocument:
		doc := composeDoc(instance.options, instance.directives, token, instance.onError)
		if instance.atDirectives && !doc.Directives.DocStart {
			instance.onError(tokenPos(token), CodeMissingChar, "Missing directives-end/doc-start indicator line", false)
		}
		instance.decorate(doc, false)
		if instance.doc != nil {
			docs = append(docs, instance.doc)
		}
		instance.doc = doc
		instance.atDirectives = false
	case TypeByteOrderMark, TypeSpace:
	case TypeComment, TypeNewline:
		instance.prelude = append(instance.prelude, token.Source)
	case TypeError:
		message := token.Message
		if token.Source != "" {
			message += ": " + jskit.JSONStringify(token.Source)
		}
		yamlError := newParseError(tokenPos(token), CodeUnexpectedToken, message)
		if instance.atDirectives || instance.doc == nil {
			instance.errors = append(instance.errors, yamlError)
		} else {
			instance.doc.Errors = append(instance.doc.Errors, yamlError)
		}
	case TypeDocEnd:
		if instance.doc == nil {
			message := "Unexpected doc-end without preceding document"
			instance.errors = append(instance.errors, newParseError(tokenPos(token), CodeUnexpectedToken, message))
			break
		}
		instance.doc.Directives.DocEnd = true
		comment, end := resolveEnd(token.End, token.Offset+UTF16Length(token.Source), instance.doc.Options.Strict, instance.onError)
		instance.decorate(instance.doc, true)
		if comment != "" {
			instance.doc.Comment = appendComment(instance.doc.Comment, comment)
		}
		instance.doc.Range[2] = end
	default:
		instance.errors = append(instance.errors, newParseError(tokenPos(token), CodeUnexpectedToken, "Unsupported token "+string(token.Type)))
	}
	return docs
}

func (instance *composer) end(forceDoc bool, endOffset int, docs []*Document) []*Document {
	if instance.doc != nil {
		instance.decorate(instance.doc, true)
		docs = append(docs, instance.doc)
		instance.doc = nil
	} else if forceDoc {
		doc := newComposedDocument(instance.options, instance.directives)
		if instance.atDirectives {
			instance.onError(offsetPos(endOffset), CodeMissingChar, "Missing directives-end indicator line", false)
		}
		doc.Range = [3]int{0, endOffset, endOffset}
		doc.HasRange = true
		instance.decorate(doc, false)
		docs = append(docs, doc)
	}
	return docs
}
