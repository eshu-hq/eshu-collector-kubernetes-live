// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	sdkidentity "github.com/eshu-hq/eshu-sdk/factschema/identity"
)

// Stable-ID derivation resolves through the published factschema identity
// package; the parity proof test pins byte-identical IDs on the fixture pack.

// stableID returns a deterministic identifier for one fact-adjacent payload.
func stableID(factType string, identity map[string]any) string {
	return sdkidentity.StableID(factType, identity)
}
