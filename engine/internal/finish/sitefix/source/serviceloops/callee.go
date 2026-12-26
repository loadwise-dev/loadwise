package serviceloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type relatedLocation struct {
	file    string
	line    int
	column  int
	message string
}

type calleeHelper struct {
	file        *sitefix.File
	declaration *ast.Node
}

func clientFamily(message string) string {
	if strings.Contains(message, "`In(ids)`") {
		return "typeorm"
	}
	if strings.Contains(message, "`{ in: ids }`") {
		return "prisma"
	}
	return ""
}

func isHelperFunction(node *ast.Node) bool {
	return (ast.IsMethodDeclaration(node) || ast.IsFunctionDeclaration(node)) && node.Body() != nil && node.Name() != nil
}

func enclosingNamedFunction(node *ast.Node) *ast.Node {
	for current := node; current != nil; current = current.Parent {
		if isHelperFunction(current) {
			return current
		}
	}
	return nil
}

func relatedLocations(finding *jsv.Object) []relatedLocation {
	raw, ok := finding.Get("related").([]any)
	if !ok {
		return nil
	}
	out := make([]relatedLocation, 0, len(raw))
	for _, item := range raw {
		obj, ok := item.(*jsv.Object)
		if !ok {
			return nil
		}
		file, fileOK := obj.Get("file").(string)
		line, lineOK := obj.Int("line")
		column, colOK := obj.Int("column")
		if !fileOK || !lineOK || !colOK {
			return nil
		}
		message, _ := obj.Get("message").(string)
		out = append(out, relatedLocation{file: file, line: line, column: column, message: message})
	}
	return out
}

func directCallee(related []relatedLocation, name string, load sitefix.Loader) *calleeHelper {
	if len(related) == 0 || load == nil {
		return nil
	}
	var found *calleeHelper
	for _, location := range related {
		file := load.Load(location.file)
		if file == nil || file.Source == nil {
			return nil
		}
		offset := sitefix.OffsetAt(file, location.line, location.column)
		token := sitefix.InnermostNodeAt(file.Source, offset)
		if token == nil {
			return nil
		}
		declaration := enclosingNamedFunction(token)
		if declaration == nil || fixkit.TextOf(file.Source, declaration.Name()) != name {
			return nil
		}
		if found != nil && found.declaration != declaration {
			return nil
		}
		found = &calleeHelper{file: file, declaration: declaration}
	}
	return found
}
