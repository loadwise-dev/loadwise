//go:build !lwonly || lwonly_H_sec_request_forgery_collection

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgerycollection"
