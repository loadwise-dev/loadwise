//go:build !lwonly || lwonly_R_perf_query_loops_guard

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
