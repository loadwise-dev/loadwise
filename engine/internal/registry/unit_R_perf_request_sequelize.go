//go:build !lwonly || lwonly_R_perf_request_sequelize

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
