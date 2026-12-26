// Package frontend ports the frontend performance site-fix builders: frontend-fixes, passive-listener, and
// template-tracking-fixes.
package frontend

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
)

// Builders returns the site-fix builders ported by this package.
func Builders() sitefix.Registry {
	return sitefix.Registry{
		"dom-unthrottled-scroll-resize": passiveListenerFix,
		"angular-default-change-detection": fixkit.RequireReview(
			"OnPush skips change detection for @Input() objects mutated in place; confirm inputs are immutable or signal/observable-driven.",
			angularOnPushFix,
			nil,
		),
		"react-fetch-in-effect-no-abort": reactFetchAbortFix,
		"dom-listener-without-cleanup":   domListenerCleanupFix,
		"angular-subscribe-without-cleanup": fixkit.RequireReview(
			"Confirm `takeUntilDestroyed()` is called inside an injection context (constructor or field initializer).",
			angularSubscribeCleanupFix,
			nil,
		),
		"frontend-barrel-heavy-import":  barrelHeavyImportFix,
		"angular-ngfor-missing-trackby": angularTrackingFix,
		"vue-v-for-missing-key":         vueTrackingFix,
	}
}
