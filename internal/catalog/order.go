package catalog

import "strings"

// Recommended is the provider every model menu lists first.
const Recommended = "heimdallm"

// ProviderOf is the provider of a model reference: what comes before its first "/" ("" for a bare name).
func ProviderOf(ref string) string {
	p, _, ok := strings.Cut(ref, "/")
	if !ok {
		return ""
	}
	return p
}

// MenuLess orders the models of a menu: by provider, Heimdallm's first and then the others in alphabetical order, so that each
// provider's models stand together; within a provider favorites first, then by reference. provider is a model's provider, "" to take
// it from the reference.
func MenuLess(aProvider, aRef string, aFav bool, bProvider, bRef string, bFav bool) bool {
	if aProvider == "" {
		aProvider = ProviderOf(aRef)
	}
	if bProvider == "" {
		bProvider = ProviderOf(bRef)
	}
	if ra, rb := aProvider == Recommended, bProvider == Recommended; ra != rb {
		return ra
	}
	if aProvider != bProvider {
		return aProvider < bProvider
	}
	if aFav != bFav {
		return aFav
	}
	return aRef < bRef
}
