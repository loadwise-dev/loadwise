// Port of lib/performance/types/model-fallback.ts.
package model

// ModelFamily is the ORM a project-model receiver is recognised as when the ORM package's own types are missing.
type ModelFamily string

const (
	ModelFamilyTypeorm   ModelFamily = "typeorm"
	ModelFamilyMongoose  ModelFamily = "mongoose"
	ModelFamilySequelize ModelFamily = "sequelize"
	ModelFamilyDrizzle   ModelFamily = "drizzle"
	ModelFamilyKnex      ModelFamily = "knex"
	ModelFamilyKysely    ModelFamily = "kysely"
)

type ModelFallback struct {
	Orm      ModelFamily
	Packages []string
}
