//go:build !lwonly || lwonly_R_sec_injection_request_forgery

package registry

import _ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
