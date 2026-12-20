//go:build !lwonly || lwonly_R_perf_orm_prisma

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
