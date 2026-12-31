package coreproject

// HasProviderCredentialMarker reports whether the text holds the fixed start of a provider token format.
func HasProviderCredentialMarker(text string) bool { return providerCredentialMarker.Test(text) }
