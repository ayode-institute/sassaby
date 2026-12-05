// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package sassaby exposes the notices accompanying Sassaby distributions.
package sassaby

import _ "embed"

//go:embed LICENSE
var projectLicense string

//go:embed THIRD-PARTY-NOTICES.txt
var thirdPartyNotices string

// LicenseText returns the full project license and dependency notices.
func LicenseText() string { return projectLicense + "\n" + thirdPartyNotices }
