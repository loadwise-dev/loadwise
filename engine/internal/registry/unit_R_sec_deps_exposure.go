//go:build !lwonly || lwonly_R_sec_deps_exposure

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/sec/depsexposure"
