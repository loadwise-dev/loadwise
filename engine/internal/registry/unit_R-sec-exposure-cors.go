//go:build !lwonly || lwonly_R_sec_exposure_cors

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/exposurecors"
