// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// hostScopeCursorHandle serves one claim with the given config and returns the
// exact JSON bytes of the result (without the cursor object) plus the stderr
// diagnostic text. The clock is pinned so two runs are comparable byte for
// byte.
func hostScopeCursorHandle(t *testing.T, config map[string]any) (string, string) {
	t.Helper()

	var stderr bytes.Buffer
	handler := handlerWith(&stubLiveClient{namespaces: []kuberneteslive.ObjectMeta{cannedNamespace()}})
	handler.Log = &stderr
	handler.Now = func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) }
	claim := handlerClaim()
	claim.Deadline = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	result, err := handler.Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          config,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v; host_scope_cursor must never be a process error", err)
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete; statuses = %+v", result.State, result.Statuses)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return string(raw), stderr.String()
}

func configWithCursor(cursor any) map[string]any {
	config := handlerTargetConfig()
	config["host_scope_cursor"] = cursor
	return config
}

// TestHostScopeCursorFailsOpenToFullScan proves a host_scope_cursor that
// cannot confirm the snapshot never fails the claim and never changes the
// result: a foreign-guard cursor and every malformed or oversized value yield
// the same full complete result as a claim with no cursor. A malformed value
// adds exactly one bounded ignored_invalid line that never echoes its content,
// and every claim logs exactly one decision line (miss here).
func TestHostScopeCursorFailsOpenToFullScan(t *testing.T) {
	t.Parallel()

	golden, goldenLog := hostScopeCursorHandle(t, handlerTargetConfig())
	if strings.Count(goldenLog, `"event":"scope_cursor"`) != 1 ||
		!strings.Contains(goldenLog, `"event":"scope_cursor","cursor_decision":"miss"}`) {
		t.Fatalf("baseline log = %q, want exactly one miss decision", goldenLog)
	}

	cases := []struct {
		name         string
		cursor       any
		wantInvalid  string
		wantDecision string
	}{
		{"foreign guard", map[string]any{
			"cursor_value": "resourceVersion-42",
			"etag":         "etag-1",
			"serial":       "7",
			"watermark_at": "2026-12-27T11:00:00Z",
			"metadata":     map[string]any{"config_fingerprint": "abc", "digest_version": "1"},
			"cas_version":  float64(3),
			"updated_at":   "2026-12-27T11:00:00Z",
		}, "", `"cursor_decision":"miss","reason":"other"`},
		{"null", nil, "", `"cursor_decision":"miss"}`},
		{"not an object", "just-a-string", "not_object", `"cursor_decision":"miss"}`},
		{"unknown field", map[string]any{"surprise": "x"}, "decode_failed", `"cursor_decision":"miss"}`},
		{"wrong type", map[string]any{"cas_version": "three"}, "decode_failed", `"cursor_decision":"miss"}`},
		{"oversized cursor value", map[string]any{"cursor_value": strings.Repeat("x", 4097)}, "bounds_exceeded", `"cursor_decision":"miss"}`},
		{"bad timestamp", map[string]any{"watermark_at": "yesterday"}, "invalid_timestamp", `"cursor_decision":"miss"}`},
		{"oversized metadata", map[string]any{"metadata": map[string]any{"k": strings.Repeat("v", 257)}}, "invalid_metadata", `"cursor_decision":"miss"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, log := hostScopeCursorHandle(t, configWithCursor(tc.cursor))
			if got != golden {
				t.Fatalf("output differs from the no-cursor run:\n got: %s\nwant: %s", got, golden)
			}
			if !strings.Contains(log, tc.wantDecision) {
				t.Fatalf("log = %q, want decision %s", log, tc.wantDecision)
			}
			switch tc.wantInvalid {
			case "":
				if strings.Count(log, `"event":"scope_cursor"`) != 1 {
					t.Fatalf("log = %q, want exactly one decision line", log)
				}
			default:
				if strings.Count(log, `"event":"scope_cursor"`) != 2 ||
					!strings.Contains(log, `"cursor_decision":"ignored_invalid"`) ||
					!strings.Contains(log, `"reason":"`+tc.wantInvalid+`"`) {
					t.Fatalf("log = %q, want one ignored_invalid line with reason %q plus one decision", log, tc.wantInvalid)
				}
			}
			if strings.Contains(log, "xxxx") || strings.Contains(log, "surprise") ||
				strings.Contains(log, "resourceVersion-42") {
				t.Fatalf("diagnostic echoed cursor content: %q", log)
			}
		})
	}
}

// TestHostScopeCursorDoesNotMutateCallerConfig proves the strip works on a
// copy: the host-owned request config keeps its key.
func TestHostScopeCursorDoesNotMutateCallerConfig(t *testing.T) {
	t.Parallel()

	config := configWithCursor(map[string]any{"cursor_value": "v"})
	hostScopeCursorHandle(t, config)
	if _, ok := config["host_scope_cursor"]; !ok {
		t.Fatal("Handle mutated the caller's config map")
	}
}
