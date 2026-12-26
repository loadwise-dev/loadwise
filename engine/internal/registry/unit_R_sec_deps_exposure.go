//go:build !lwonly || lwonly_R_sec_deps_exposure

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depsexposure"
