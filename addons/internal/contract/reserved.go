package contract

import (
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// officialNamespace is of the addons of the catalog, localNamespace of those an admin uploads
// unsigned (§2.1).
const (
	officialNamespace = "getmikan"
	localNamespace    = "local"
)

// closedNamespaces are nobody's.
var closedNamespaces = []string{"mikan", "core", "legacy", "x"}

// Reserved says whether an addon of the tier may not come in the namespace ns. The marketplace
// has signed addons alone, and local is only for unsigned ones.
func Reserved(ns string, tier addonauth.Tier) bool {
	return ns == localNamespace || slices.Contains(closedNamespaces, ns) ||
		ns == officialNamespace && tier != addonauth.TierOfficial
}
