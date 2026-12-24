// Package contract checks a manifest by the rules of mikan's addon contract (addons/spec): what
// the tier of an addon may hold, and what of a new version the registry looks at by hand.
//
// It says early what every panel would refuse, so that neither the catalog nor the registry
// publishes it. The panel decides: the capabilities of a panel and its host, the hosts of egress,
// the secrets, the scopes that need one another and the combinations K1 to K7 of the danger are
// its own to check. The one combination here is K2, by which a review counts a segment as all.
package contract
