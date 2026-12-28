//go:build !lwonly || lwonly_R_sec_files_injection

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesinjection"
