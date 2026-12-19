//go:build !lwonly || lwonly_R_sec_auth_crypto_secrets

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptosecrets"
