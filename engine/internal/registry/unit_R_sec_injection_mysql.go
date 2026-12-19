//go:build !lwonly || lwonly_R_sec_injection_mysql

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionmysql"
