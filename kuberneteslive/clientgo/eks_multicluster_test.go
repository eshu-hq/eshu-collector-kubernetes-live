// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// TestEKSMultiClusterCollectionIsolatesAFailingTarget drives the real emission
// Source over two EKS targets in two accounts through real AWS SDK and
// client-go clients: the first target's role is denied, the second collects.
// One cluster failing to assume never corrupts or starves the other, the
// failure is logged with its stage and without the external ID, and the
// adapter never issues a Secrets API call.
func TestEKSMultiClusterCollectionIsolatesAFailingTarget(t *testing.T) {
	t.Parallel()

	stub := newAWSK8sStub(t,
		&stubCluster{name: "ops-qa-one", denyAssume: true, namespaces: []string{"alpha"}},
		&stubCluster{name: "ops-qa-two", namespaces: []string{"beta", "gamma"}},
	)
	var logs bytes.Buffer
	factory := DefaultFactory(func(string) string { return "" },
		withEKSDeps(stub.deps()), WithLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	source := kuberneteslive.Source{
		Config: kuberneteslive.Config{
			CollectorInstanceID: "k8s-eks",
			Clusters: []kuberneteslive.ClusterTarget{
				eksTarget("ops-qa-one", "ops-qa-one", testRoleARN),
				eksTarget("ops-qa-two", "ops-qa-two", testRoleARNTwo),
			},
		},
		ClientFactory: factory,
	}

	_, _, err := source.Next(context.Background())
	var authErr *EKSAuthError
	if !errors.As(err, &authErr) || authErr.Stage != EKSStageAssumeRole {
		t.Fatalf("first Next() error = %v, want an assume_role EKSAuthError", err)
	}
	collected, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("second Next() = (ok=%v, err=%v), want the healthy cluster collected", ok, err)
	}
	wantScope, err := kuberneteslive.ClusterScopeID("ops-qa-two")
	if err != nil {
		t.Fatal(err)
	}
	if collected.Scope.ScopeID != wantScope {
		t.Fatalf("collected scope = %q, want %q", collected.Scope.ScopeID, wantScope)
	}
	if len(collected.Envelopes) == 0 {
		t.Fatal("healthy cluster emitted no facts")
	}
	if _, ok, err := source.Next(context.Background()); ok || err != nil {
		t.Fatalf("third Next() = (ok=%v, err=%v), want the drained batch", ok, err)
	}

	stub.mu.Lock()
	defer stub.mu.Unlock()
	for _, path := range stub.k8sPaths {
		if strings.HasPrefix(path, "ops-qa-one/") {
			t.Fatalf("denied cluster reached its API server: %s", path)
		}
		if slices.Contains(strings.Split(path, "/"), "secrets") {
			t.Fatalf("adapter issued a Secrets API call: %s", path)
		}
	}
	if len(stub.k8sPaths) == 0 {
		t.Fatal("healthy cluster issued no API calls")
	}
	for _, auth := range stub.k8sAuth {
		if !strings.HasPrefix(auth, "ops-qa-two Bearer k8s-aws-v1.") {
			t.Fatalf("API request carried %q, want only ops-qa-two bearer tokens", auth)
		}
	}
	logged := logs.String()
	if !strings.Contains(logged, `"eks_auth_stage":"assume_role"`) || !strings.Contains(logged, `"cluster_id":"ops-qa-one"`) {
		t.Fatalf("failure log = %s, want the assume_role stage for ops-qa-one", logged)
	}
	if strings.Contains(logged, testExternalID) || strings.Contains(logged, "k8s-aws-v1") {
		t.Fatalf("failure log leaks the external ID or a token: %s", logged)
	}
}

// TestEKSMultiClusterCollectionGivesEachTargetItsOwnCredentials proves two
// healthy targets in two accounts both collect, and that each one assumed its
// own role, described its own cluster with its own session, and presented
// bearer tokens only to its own API server.
func TestEKSMultiClusterCollectionGivesEachTargetItsOwnCredentials(t *testing.T) {
	t.Parallel()

	stub := newAWSK8sStub(t,
		&stubCluster{name: "ops-qa-one", namespaces: []string{"alpha"}},
		&stubCluster{name: "ops-qa-two", namespaces: []string{"beta"}},
	)
	source := kuberneteslive.Source{
		Config: kuberneteslive.Config{
			CollectorInstanceID: "k8s-eks",
			Clusters: []kuberneteslive.ClusterTarget{
				eksTarget("ops-qa-one", "ops-qa-one", testRoleARN),
				eksTarget("ops-qa-two", "ops-qa-two", testRoleARNTwo),
			},
		},
		ClientFactory: DefaultFactory(func(string) string { return "" },
			withEKSDeps(stub.deps()), WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))),
	}

	scopes := map[string]bool{}
	for range 2 {
		collected, ok, err := source.Next(context.Background())
		if err != nil || !ok {
			t.Fatalf("Next() = (ok=%v, err=%v), want both clusters collected", ok, err)
		}
		if len(collected.Envelopes) == 0 {
			t.Fatalf("scope %s emitted no facts", collected.Scope.ScopeID)
		}
		scopes[collected.Scope.ScopeID] = true
	}
	if len(scopes) != 2 {
		t.Fatalf("scopes = %v, want two distinct cluster scopes", scopes)
	}

	stub.mu.Lock()
	defer stub.mu.Unlock()
	roles := map[string]bool{}
	for _, form := range stub.assumeForms {
		roles[form.Get("RoleArn")] = true
	}
	if len(stub.assumeForms) != 2 || !roles[testRoleARN] || !roles[testRoleARNTwo] {
		t.Fatalf("AssumeRole forms = %v, want exactly one per role ARN", stub.assumeForms)
	}
	wantKeys := []string{assumedKeyPref + testAccountOne, assumedKeyPref + testAccountTwo}
	slices.Sort(stub.describeKeys)
	if !slices.Equal(stub.describeKeys, wantKeys) {
		t.Fatalf("DescribeCluster keys = %v, want one per assumed account %v", stub.describeKeys, wantKeys)
	}
	seen := map[string]bool{}
	for _, auth := range stub.k8sAuth {
		cluster, header, _ := strings.Cut(auth, " ")
		if !strings.HasPrefix(header, "Bearer k8s-aws-v1.") {
			t.Fatalf("%s API request carried %q, want a k8s-aws-v1 bearer token", cluster, header)
		}
		seen[cluster] = true
	}
	if !seen["ops-qa-one"] || !seen["ops-qa-two"] || len(seen) != 2 {
		t.Fatalf("API servers reached = %v, want each cluster reached with its own token", seen)
	}
}
