package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// PrismaSchema is a parsed `schema.prisma`: its models as table models, plus what the rules need to resolve names.
type PrismaSchema struct {
	// ListRelations maps a model and included list field to the related model.
	ListRelations map[[2]string]string `json:"-"`
	// Prisma8 distinguishes contracts from legacy schemas with explicit indexes.
	Prisma8 bool
	// BuilderFile is the editable TypeScript source of an emitted contract.
	BuilderFile string
	// Keystone can generate one file alongside hand-written Prisma models.
	KeystoneFiles map[string]bool
	// RequiredCascades records explicit database cascades on required single-column relations.
	RequiredCascades map[*ColumnForeignKey]bool `json:"-"`
	// Dialect and Provider are nil when undefined.
	Dialect               *string
	Provider              *string
	StrictUndefinedChecks bool
	NativeDistinct        bool
	Models                *jskit.Map[string, *SchemaTable]
	Views                 *jskit.Set[string]
	Enums                 *jskit.Set[string]
}
