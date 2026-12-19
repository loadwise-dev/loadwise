// Port of lib/security/types/security-check.ts.
package model

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// SecurityCheck is one security check. The analyzer only hands it nodes of the syntax kind it is registered under.
type SecurityCheck func(node *ast.Node, context *SecurityRuleContext)

// SecurityCheckMethod declares a check through a method so a check may ask for a narrower node type than `Node`.
type SecurityCheckMethod struct {
	Check SecurityCheck
}

// SecurityCheckModule holds the checks of one rule group, keyed by `ts.SyntaxKind` name.
type SecurityCheckModule struct {
	Checks *jskit.Map[string, []SecurityCheck]
}
