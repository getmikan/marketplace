// Package registry is the registry of community addons on protocol v3, getmikan/marketplace-community:
// addons of other authors, which mikan lists and does not vouch for. What it has lies in Git under
// v3/, and the job of the registry signs the root over it on every run.
//
//	v3/publishers/<ns>.json       whose a namespace is: his number on GitHub, his key and its rotations
//	v3/addons/<ns>/<name>.json    an addon: its repository and the last versions of it
//	v3/manifests/<sha256>.json    the manifest of a version as its author signed it, and .sig
//	v3/revoked.json               what a maintainer took back
//
// An author puts mikan.addon.json with its .sig into the latest release of his repository, which has
// the topic mikan-addon. A run (MakePlan) reads the repositories and puts on main what may go there by
// itself: a new version that asks for nothing new, and a key its owner changed by a rotation. The rest
// waits for a maintainer in a pull request, and what no pull request could let in is refused. An addon
// never leaves the registry by itself, as servers stop what is gone from the root: not when its
// repository is archived, and not when it is deleted.
//
// Tree.Publish holds everything in Git to the same rules once more: a file put there by hand gets no
// further than one an author uploaded.
package registry

// Topic is the GitHub topic by which a repository is found.
const Topic = "mikan-addon"

// PublicKey is the public half of the registry's key, the same one the registry of protocol v2 is
// signed with: mikan's internal/release.CommunityKey.
const PublicKey = "ed25519:MCowBQYDK2VwAyEABKCw8Uf/qo3xSrYL+jwWyEThn/PXxHh0FiJvLDowmdc="

// keepVersions is how many versions of an addon the registry has. Each is two files of a release,
// and there is no going back to one that is gone from it.
const keepVersions = 5
