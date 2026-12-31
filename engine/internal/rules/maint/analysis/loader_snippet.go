package analysis

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	loaderSnippetReason = "This code belongs to a service's script loader snippet. Replace the snippet as a unit with the version the service supplies."
	maxSnippetBytes     = 8 * 1024
)

var (
	remoteScript   = regexp.MustCompile("['\"`](?:https?:)?//[\\w.-]+\\.[a-z]{2,}/[^'\"`\\s]*")
	sourceSet      = regexp.MustCompile(`\.src\s*=[^=]`)
	firstScript    = regexp.MustCompile(`getElementsByTagName\(\s*(?:['"]script['"]|\w+)\s*\)\s*\[\s*0\s*\]`)
	queueArguments = regexp.MustCompile(`\.push\((?:arguments\b|[^;{}]*\bcall\(\s*arguments\b)|\bcall\(\s*arguments\b[^;{}]*\)`)
)

// Services hand out one function that queues calls while their own script
// loads. All three parts are needed: the queue, the remote address and the
// insertion before the page's first script tag.
func isLoaderSnippet(text string) bool {
	return len(text) <= maxSnippetBytes && strings.Contains(text, "createElement(") && strings.Contains(text, ".insertBefore(") &&
		sourceSet.MatchString(text) && firstScript.MatchString(text) && remoteScript.MatchString(text) && queueArguments.MatchString(text)
}

// inLoaderSnippet looks at the functions and statements around the finding. A
// module that also holds application code is only covered inside its loader.
func inLoaderSnippet(source *ast.SourceFile, finding *rule.Finding) bool {
	if !strings.Contains(source.Text(), ".insertBefore(") {
		return false
	}
	_, pos := containingStatementIndex(source, finding)
	for node := astnav.GetTokenAtPosition(source, pos); node != nil && !ast.IsSourceFile(node); node = node.Parent {
		if !ast.IsFunctionLike(node) && !ast.IsExpressionStatement(node) {
			continue
		}
		text := tsx.Text(source, node)
		if len(text) > maxSnippetBytes {
			return false
		}
		if isLoaderSnippet(text) {
			return true
		}
	}
	return false
}
