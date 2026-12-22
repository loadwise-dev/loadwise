# PostgreSQL parser expectations

`cases.json` is written by `node engine/internal/pgquery/testdata/generate.mjs` from npm libpg-query.
`migration_cases.json` holds the SQL of the migration goldens of the TypeScript engine with what npm libpg-query
parsed. It was recorded from the last commit that had the TypeScript engine and is now changed by hand.
