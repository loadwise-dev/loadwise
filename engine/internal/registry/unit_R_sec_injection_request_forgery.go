//go:build !lwonly || lwonly_R_sec_injection_request_forgery

package registry

import _ "github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionrequestforgery"
