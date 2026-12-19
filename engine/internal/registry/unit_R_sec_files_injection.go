//go:build !lwonly || lwonly_R_sec_files_injection

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/sec/filesinjection"
