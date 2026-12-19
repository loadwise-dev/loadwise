// Port of lib/performance/types/prisma-schema.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// PrismaSchema is a parsed `schema.prisma`: its models as table models, plus what the rules need to resolve names.
type PrismaSchema struct {
	// Dialect and Provider are nil when undefined.
	Dialect               *string
	Provider              *string
	StrictUndefinedChecks bool
	NativeDistinct        bool
	Models                *jskit.Map[string, *SchemaTable]
	Views                 *jskit.Set[string]
	Enums                 *jskit.Set[string]
}
