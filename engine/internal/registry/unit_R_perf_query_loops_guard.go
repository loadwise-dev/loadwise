//go:build !lwonly || lwonly_R_perf_query_loops_guard

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
