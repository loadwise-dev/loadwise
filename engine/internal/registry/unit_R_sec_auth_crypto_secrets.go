//go:build !lwonly || lwonly_R_sec_auth_crypto_secrets

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptosecrets"
