//go:build !lwonly || lwonly_R_sec_injection_mysql

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionmysql"
