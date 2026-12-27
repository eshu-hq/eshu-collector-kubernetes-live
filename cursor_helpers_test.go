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

	"github.com/eshu-hq/eshu-collector-kubernetes-live/internal/scopecursor"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// cursorBaseTime pins the handler clock for the cursor tests so full_at and
// the 24h backstop are deterministic.
var cursorBaseTime = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

// cursorClient is a stub cluster whose workloads, service coverage, and
// ingresses the cursor tests can vary between claims.
type cursorClient struct {
	*stubLiveClient
	deployments     []kuberneteslive.WorkloadObject
	servicesPartial bool
	ingresses       []kuberneteslive.IngressObject
}

func (c *cursorClient) ListDeployments(context.Context) (kuberneteslive.ListResult[kuberneteslive.WorkloadObject], error) {
	return kuberneteslive.ListResult[kuberneteslive.WorkloadObject]{
		Items: append([]kuberneteslive.WorkloadObject(nil), c.deployments...),
	}, nil
}

func (c *cursorClient) ListServices(context.Context) (kuberneteslive.ListResult[kuberneteslive.ServiceObject], error) {
	if c.servicesPartial {
		return kuberneteslive.ListResult[kuberneteslive.ServiceObject]{
			Partial: true, Reason: kuberneteslive.WarningForbiddenResource,
		}, nil
	}
	return emptyList[kuberneteslive.ServiceObject](), nil
}

func (c *cursorClient) ListIngresses(context.Context) (kuberneteslive.ListResult[kuberneteslive.IngressObject], error) {
	return kuberneteslive.ListResult[kuberneteslive.IngressObject]{
		Items: append([]kuberneteslive.IngressObject(nil), c.ingresses...),
	}, nil
}

func newCursorClient(deployments ...kuberneteslive.WorkloadObject) *cursorClient {
	return &cursorClient{
		stubLiveClient: &stubLiveClient{namespaces: []kuberneteslive.ObjectMeta{cannedNamespace()}},
		deployments:    deployments,
	}
}

func cursorDeployment(name, image string) kuberneteslive.WorkloadObject {
	return kuberneteslive.WorkloadObject{
		Meta: kuberneteslive.ObjectMeta{
			APIGroup: "apps", Version: "v1", Resource: "deployments",
			Namespace: "default", Name: name, UID: "uid-" + name,
		},
		Selector:   map[string]string{"app": name},
		Containers: []kuberneteslive.ContainerSummary{{Name: "app", Image: image}},
	}
}

// cursorRun is one served claim: the handler outcome, the exact stdout
// bytes scopecursor.Encode writes for it, and the stderr diagnostics.
type cursorRun struct {
	result sdk.Result
	update *scopecursor.Update
	stdout string
	log    string
}

// wireCursor decodes the top-level cursor object from the encoded stdout, or
// nil when the line carries none.
func (r cursorRun) wireCursor(t *testing.T) map[string]any {
	t.Helper()
	var wire map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &wire); err != nil {
		t.Fatalf("decode stdout: %v", err)
	}
	cursor, ok := wire["cursor"]
	if !ok {
		return nil
	}
	typed, ok := cursor.(map[string]any)
	if !ok {
		t.Fatalf("cursor = %T, want object", cursor)
	}
	return typed
}

// decisions returns the cursor_decision values logged in order.
func (r cursorRun) decisions(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(r.log), "\n") {
		if !strings.Contains(line, `"event":"scope_cursor"`) {
			continue
		}
		var record struct {
			Decision string `json:"cursor_decision"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode decision line %q: %v", line, err)
		}
		entry := record.Decision
		if record.Reason != "" {
			entry += ":" + record.Reason
		}
		out = append(out, entry)
	}
	return out
}

func serveCursorClaim(t *testing.T, client kuberneteslive.Client, now time.Time, config map[string]any) cursorRun {
	t.Helper()
	handler := handlerWith(client)
	handler.Now = func() time.Time { return now }
	claim := handlerClaim()
	claim.Deadline = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return serveWith(t, handler, claim, config)
}

func serveWith(t *testing.T, handler Handler, claim sdk.Claim, config map[string]any) cursorRun {
	t.Helper()
	var stderr bytes.Buffer
	handler.Log = &stderr
	result, update, err := handler.HandleWithCursor(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          config,
	})
	if err != nil {
		t.Fatalf("HandleWithCursor() error = %v", err)
	}
	var stdout bytes.Buffer
	if err := scopecursor.Encode(&stdout, result, update); err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return cursorRun{result: result, update: update, stdout: stdout.String(), log: stderr.String()}
}

// hostCursorFromWire turns an emitted wire cursor into the host_scope_cursor
// object the host injects on the next claim, the way extensionhost persists
// it (cursor_value and metadata kept, CAS version and updated_at stamped).
func hostCursorFromWire(t *testing.T, cursor map[string]any, updatedAt time.Time) map[string]any {
	t.Helper()
	if cursor == nil {
		t.Fatal("no wire cursor to round-trip")
	}
	return applyWireCursorToHost(t, nil, cursor, updatedAt)
}

// applyWireCursorToHost models core Eshu's collector_scope_cursors persistence
// across claims: nil or hold=true leaves the prior stored cursor untouched,
// while any non-hold advance replaces the stored cursor fields with the
// emitted update and bumps cas_version and updated_at.
func applyWireCursorToHost(t *testing.T, prev, wire map[string]any, updatedAt time.Time) map[string]any {
	t.Helper()
	if wire == nil {
		return prev
	}
	if hold, _ := wire["hold"].(bool); hold {
		return prev
	}
	nextVersion := float64(1)
	if prev != nil {
		if v, ok := prev["cas_version"].(float64); ok {
			nextVersion = v + 1
		}
	}
	host := map[string]any{
		"cas_version": nextVersion,
		"updated_at":  updatedAt.UTC().Format(time.RFC3339),
	}
	for _, key := range []string{"cursor_value", "etag", "serial", "watermark_at", "metadata"} {
		if value, ok := wire[key]; ok {
			host[key] = value
		}
	}
	return host
}

// assertUnconfirmedSentinel asserts that run emitted the bare unconfirmed
// sentinel advance (hold=false and etag/serial/watermark_at/metadata omitted)
// on both the Go update and the encoded wire JSON.
func assertUnconfirmedSentinel(t *testing.T, run cursorRun) {
	t.Helper()
	if run.update == nil {
		t.Fatal("update = nil, want unconfirmed sentinel")
	}
	if err := scopecursor.ValidateUpdate(run.update); err != nil {
		t.Fatalf("ValidateUpdate(sentinel) error = %v", err)
	}
	if run.update.Hold || run.update.CursorValue != cursorUnconfirmedSentinel ||
		run.update.ETag != "" || run.update.Serial != "" ||
		run.update.WatermarkAt != "" || len(run.update.Metadata) != 0 {
		t.Fatalf("update = %+v, want bare unconfirmed sentinel", run.update)
	}
	cursor := run.wireCursor(t)
	if len(cursor) != 1 || cursor["cursor_value"] != cursorUnconfirmedSentinel {
		t.Fatalf("cursor = %v, want exactly {\"cursor_value\":%q}", cursor, cursorUnconfirmedSentinel)
	}
	for _, forbidden := range []string{"hold", "etag", "serial", "watermark_at", "metadata"} {
		if _, present := cursor[forbidden]; present {
			t.Fatalf("unconfirmed sentinel wire cursor carried %q: %v", forbidden, cursor)
		}
	}
}

// guardedCursor builds a host cursor carrying the given digest and guard
// metadata, for tests that need one guard field wrong.
func guardedCursor(digest, fingerprint, digestVersion string, fullAt time.Time) map[string]any {
	return map[string]any{
		"cursor_value": digest,
		"metadata": map[string]any{
			scopecursor.MetaConfigFingerprint: fingerprint,
			scopecursor.MetaDigestVersion:     digestVersion,
			scopecursor.MetaFullAt:            fullAt.UTC().Format(time.RFC3339),
		},
		"cas_version": float64(1),
		"updated_at":  fullAt.UTC().Format(time.RFC3339),
	}
}

func withHostCursor(config map[string]any, cursor any) map[string]any {
	out := make(map[string]any, len(config)+1)
	for k, v := range config {
		out[k] = v
	}
	out[scopecursor.HostConfigKey] = cursor
	return out
}

func assertDecisions(t *testing.T, run cursorRun, want ...string) {
	t.Helper()
	got := run.decisions(t)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("cursor decisions = %v, want %v\nlog: %s", got, want, run.log)
	}
}

func assertValidResult(t *testing.T, result sdk.Result) {
	t.Helper()
	if _, err := sdk.NewValidator(Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult(%s) error = %v", result.State, err)
	}
}
