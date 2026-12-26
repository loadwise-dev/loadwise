package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// PrismaSchema is a parsed `schema.prisma`: its models as table models, plus what the rules need to resolve names.
type PrismaSchema struct {
	// Prisma8 distinguishes contracts from legacy schemas with explicit indexes.
	Prisma8 bool
	// BuilderFile is the editable TypeScript source of an emitted contract.
	BuilderFile string
	// Keystone can generate one file alongside hand-written Prisma models.
	KeystoneFiles map[string]bool
	// Dialect and Provider are nil when undefined.
	Dialect               *string
	Provider              *string
	StrictUndefinedChecks bool
	NativeDistinct        bool
	Models                *jskit.Map[string, *SchemaTable]
	Views                 *jskit.Set[string]
	Enums                 *jskit.Set[string]
}
