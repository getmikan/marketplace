// Package official holds the addons of the catalog to what the contract of mikan lets each of them
// be (§16.3 of the specification of v3), before an image is built and a root is signed.
//
//	Bot.Check      the bot against the list ci of spec/official/telegram.json. A check of that list
//	               this package does not know fails, so that none is passed by
//	Adapter.Check  a payment adapter against its sample and the settings of its v1
//	Changes        what a version asks for that the last one did not, for the reviewer
//
// The panel grants these addons rights no author gets, and installs the bot without a word to the
// admin: what slips through here nobody looks at again.
package official
