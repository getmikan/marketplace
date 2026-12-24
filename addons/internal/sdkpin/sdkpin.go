// Package sdkpin holds the module to one dependency, mikan's Go SDK.
//
// The SDK reads and signs every document of addon protocol v3, and it stands on the standard
// library alone. A second parser of signatures or manifests here would be one more place for
// the panel, the host and the marketplace to disagree in.
package sdkpin

import _ "github.com/Miroshka000/mikan/sdk/addon-go/manifest" // keeps the requirement in go.mod
