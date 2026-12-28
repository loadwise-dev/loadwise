//go:build !lwonly || lwonly_R_rel_migrations

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/migrations"
