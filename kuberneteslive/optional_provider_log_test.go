// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
)

// TestProviderResolutionsAreLogged pins the operator signal for
// eshu-hq/eshu-collector-kubernetes-live#45: one structured line carries the
// ExternalSecret provider resolution counts, and none is written when no
// ExternalSecret needed resolution.
func TestProviderResolutionsAreLogged(t *testing.T) {
	t.Parallel()

	counts := map[string]int{
		ProviderResolutionResolved:          3,
		ProviderResolutionStoreNotFound:     2,
		ProviderResolutionProviderAmbiguous: 1,
		ProviderResolutionUnsupportedRef:    4,
	}
	for name, test := range map[string]struct {
		counts map[string]int
		lines  int
	}{
		"counts": {counts, 1},
		"none":   {nil, 0},
	} {
		client := coreObjectsClient()
		client.optional.ProviderResolutions = test.counts
		var buf bytes.Buffer
		source := portedNewSource(client)
		source.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
		if _, _, err := source.Next(context.Background()); err != nil {
			t.Fatalf("%s: Next() error = %v", name, err)
		}
		lines := 0
		for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
			var entry map[string]any
			if err := json.Unmarshal(line, &entry); err != nil {
				t.Fatalf("%s: log line %q: %v", name, line, err)
			}
			if entry["msg"] != "kubernetes live external secret provider resolution" {
				continue
			}
			lines++
			want := map[string]float64{
				ProviderResolutionResolved: 3, ProviderResolutionStoreNotFound: 2, ProviderResolutionProviderAmbiguous: 1,
				ProviderResolutionMixedStores: 0, ProviderResolutionUnsupportedRef: 4,
			}
			for field, value := range want {
				if entry[field] != value {
					t.Errorf("%s: log %s = %v, want %v", name, field, entry[field], value)
				}
			}
			if entry["cluster_id"] == "" || entry["phase"] != "discovery" {
				t.Errorf("%s: log line %v lacks cluster_id or phase", name, entry)
			}
		}
		if lines != test.lines {
			t.Fatalf("%s: resolution log lines = %d, want %d", name, lines, test.lines)
		}
	}
}
