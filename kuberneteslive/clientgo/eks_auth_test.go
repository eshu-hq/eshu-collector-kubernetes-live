// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

const (
	testRoleARN     = "arn:aws:iam::111122223333:role/eshu-aws-collector-cross-account-role"
	testExternalID  = "eshu-ops-qa-collector"
	ambientAccount  = "999988887777"
	testAccountOne  = "111122223333"
	testAccountTwo  = "444455556666"
	testRoleARNTwo  = "arn:aws:iam::444455556666:role/eshu-aws-collector-cross-account-role"
	assumedKeyPref  = "ASIA"
	ambientAccessID = "AKIAAMBIENT"
)

var credentialPattern = regexp.MustCompile(`Credential=([A-Z0-9]+)/`)

// stubCluster describes one fake EKS cluster behind the shared stub.
type stubCluster struct {
	name string
	// describeName is the name DescribeCluster returns; empty echoes name.
	describeName string
	// endpoint, caData override the DescribeCluster payload when set.
	endpoint string
	caData   *string
	// denyAssume makes AssumeRole fail for this cluster's account.
	denyAssume bool
	// namespaces are the namespace names the fake API server lists.
	namespaces []string
}

// awsK8sStub is one TLS server that plays STS, the EKS control plane API, and
// each cluster's Kubernetes API server (under /k8s/<name>), so a real AWS SDK
// and a real client-go client run against it end to end.
type awsK8sStub struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	clusters map[string]*stubCluster
	// callerAccountOverride forces GetCallerIdentity to report this account.
	callerAccountOverride string
	assumeForms           []url.Values
	identityKeys          []string
	describeKeys          []string
	k8sPaths              []string
	k8sAuth               []string
}

func newAWSK8sStub(t *testing.T, clusters ...*stubCluster) *awsK8sStub {
	t.Helper()
	stub := &awsK8sStub{t: t, clusters: map[string]*stubCluster{}}
	for _, cluster := range clusters {
		stub.clusters[cluster.name] = cluster
	}
	stub.server = httptest.NewTLSServer(http.HandlerFunc(stub.serve))
	t.Cleanup(stub.server.Close)
	return stub
}

// caPEM is the stub server's certificate, the CA EKS would hand back.
func (s *awsK8sStub) caPEM() []byte {
	cert := s.server.Certificate()
	return []byte("-----BEGIN CERTIFICATE-----\n" +
		base64.StdEncoding.EncodeToString(cert.Raw) + "\n-----END CERTIFICATE-----\n")
}

func (s *awsK8sStub) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/":
		s.serveSTS(w, r)
	case strings.HasPrefix(r.URL.Path, "/clusters/"):
		s.serveDescribe(w, r)
	case strings.HasPrefix(r.URL.Path, "/k8s/"):
		s.serveKubernetes(w, r)
	default:
		http.NotFound(w, r)
	}
}

func accessKey(r *http.Request) string {
	if m := credentialPattern.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		return m[1]
	}
	return ""
}

func (s *awsK8sStub) serveSTS(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml")
	switch form.Get("Action") {
	case "AssumeRole":
		s.assumeForms = append(s.assumeForms, form)
		account := regexp.MustCompile(`arn:aws[a-z-]*:iam::(\d{12}):`).FindStringSubmatch(form.Get("RoleArn"))[1]
		for _, cluster := range s.clusters {
			if cluster.denyAssume && s.accountOf(cluster) == account {
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>not authorized to assume</Message></Error><RequestId>r1</RequestId></ErrorResponse>`)
				return
			}
		}
		_, _ = fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>%s%s</AccessKeyId><SecretAccessKey>secret</SecretAccessKey><SessionToken>session</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials><AssumedRoleUser><AssumedRoleId>AROA:eshu-collector-scope-read</AssumedRoleId><Arn>arn:aws:sts::%s:assumed-role/x/eshu-collector-scope-read</Arn></AssumedRoleUser></AssumeRoleResult><ResponseMetadata><RequestId>r2</RequestId></ResponseMetadata></AssumeRoleResponse>`, assumedKeyPref, account, account)
	case "GetCallerIdentity":
		key := accessKey(r)
		s.identityKeys = append(s.identityKeys, key)
		account := ambientAccount
		if strings.HasPrefix(key, assumedKeyPref) {
			account = strings.TrimPrefix(key, assumedKeyPref)
		}
		if s.callerAccountOverride != "" {
			account = s.callerAccountOverride
		}
		_, _ = fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:sts::%s:assumed-role/x/y</Arn><UserId>AROA</UserId><Account>%s</Account></GetCallerIdentityResult><ResponseMetadata><RequestId>r3</RequestId></ResponseMetadata></GetCallerIdentityResponse>`, account, account)
	default:
		http.Error(w, "unexpected sts action", http.StatusBadRequest)
	}
}

// accountOf maps a stub cluster to the account its role lives in.
func (s *awsK8sStub) accountOf(c *stubCluster) string {
	if strings.HasSuffix(c.name, "-two") {
		return testAccountTwo
	}
	return testAccountOne
}

func (s *awsK8sStub) serveDescribe(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/clusters/")
	s.mu.Lock()
	s.describeKeys = append(s.describeKeys, accessKey(r))
	cluster := s.clusters[name]
	s.mu.Unlock()
	if cluster == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"No cluster found"}`)
		return
	}
	describe := cluster.describeName
	if describe == "" {
		describe = cluster.name
	}
	endpoint := cluster.endpoint
	if endpoint == "" {
		endpoint = s.server.URL + "/k8s/" + cluster.name
	}
	ca := base64.StdEncoding.EncodeToString(s.caPEM())
	if cluster.caData != nil {
		ca = *cluster.caData
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"cluster": map[string]any{
		"name": describe, "endpoint": endpoint, "certificateAuthority": map[string]any{"data": ca},
	}})
}

func (s *awsK8sStub) serveKubernetes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/k8s/")
	name, path, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	s.k8sPaths = append(s.k8sPaths, name+"/"+path)
	s.k8sAuth = append(s.k8sAuth, name+" "+r.Header.Get("Authorization"))
	cluster := s.clusters[name]
	s.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer k8s-aws-v1.") {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Unauthorized","code":401}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if cluster == nil || strings.HasPrefix(path, "apis/") && strings.Count(path, "/") < 3 {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
		return
	}
	items := []map[string]any{}
	if strings.HasSuffix(path, "api/v1/namespaces") {
		for _, ns := range cluster.namespaces {
			items = append(items, map[string]any{"metadata": map[string]any{"name": ns, "uid": name + "-" + ns}})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"resourceVersion": "1"}, "items": items})
}

// deps returns eksDeps that point the real AWS SDK clients at the stub with
// static ambient credentials, so no shared AWS config or network is touched.
func (s *awsK8sStub) deps() eksDeps {
	deps := defaultEKSDeps()
	deps.loadConfig = func(_ context.Context, region string) (aws.Config, error) {
		return aws.Config{
			Region:       region,
			Credentials:  aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(ambientAccessID, "ambient-secret", "")),
			HTTPClient:   s.server.Client(),
			BaseEndpoint: aws.String(s.server.URL),
		}, nil
	}
	return deps
}

func eksTarget(clusterID, clusterName, roleARN string) kuberneteslive.ClusterTarget {
	target := kuberneteslive.ClusterTarget{
		ClusterID: clusterID, Provider: "eks", SourceURI: "https://kubernetes.default.svc",
		AWS: &kuberneteslive.AWSTarget{Region: "us-east-1"},
		EKS: &kuberneteslive.EKSTarget{ClusterName: clusterName},
	}
	if roleARN != "" {
		target.AWS.AssumeRole = &kuberneteslive.AWSAssumeRole{Mode: "central_assume_role", RoleARN: roleARN, ExternalID: testExternalID}
	}
	return target
}

// TestEKSConnectAssumesTheRoleVerifiesTheAccountAndDescribesTheCluster proves
// the whole credential path against real SDK clients: AssumeRole carries the
// role, external ID, and fixed session name; identity and DescribeCluster run
// with the assumed credentials; the resulting REST config reads the cluster
// with a bearer token.
func TestEKSConnectAssumesTheRoleVerifiesTheAccountAndDescribesTheCluster(t *testing.T) {
	t.Parallel()

	stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa", namespaces: []string{"default"}})
	auth, err := resolveAuth(context.Background(), func(string) string { return "" },
		eksTarget("ops-qa-1", "ops-qa", testRoleARN), stub.deps())
	if err != nil {
		t.Fatalf("resolveAuth() error = %v", err)
	}
	if auth.Mode != AuthModeEKS {
		t.Fatalf("Mode = %q, want %q", auth.Mode, AuthModeEKS)
	}
	if len(stub.assumeForms) != 1 {
		t.Fatalf("AssumeRole calls = %d, want exactly 1 (eager retrieve, cached)", len(stub.assumeForms))
	}
	form := stub.assumeForms[0]
	if form.Get("RoleArn") != testRoleARN || form.Get("ExternalId") != testExternalID ||
		form.Get("RoleSessionName") != "eshu-collector-scope-read" {
		t.Fatalf("AssumeRole form = %v, want role, external id, and the fixed session name", form)
	}
	if got := stub.identityKeys; len(got) != 1 || got[0] != assumedKeyPref+testAccountOne {
		t.Fatalf("GetCallerIdentity keys = %v, want one call with the assumed credentials", got)
	}
	if got := stub.describeKeys; len(got) != 1 || got[0] != assumedKeyPref+testAccountOne {
		t.Fatalf("DescribeCluster keys = %v, want one call with the assumed credentials", got)
	}

	clientset, err := NewClientset(auth)
	if err != nil {
		t.Fatalf("NewClientset() error = %v", err)
	}
	list, err := clientset.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("List namespaces through the EKS config error = %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Name != "default" {
		t.Fatalf("namespaces = %v, want the stub cluster's default namespace", list.Items)
	}
	if len(stub.k8sAuth) != 1 || !strings.HasPrefix(stub.k8sAuth[0], "ops-qa Bearer k8s-aws-v1.") {
		t.Fatalf("API server saw %v, want one request with a k8s-aws-v1 bearer token", stub.k8sAuth)
	}
}

// TestEKSConnectWithoutAssumeRoleUsesAmbientCredentials proves the ambient
// path never calls AssumeRole or GetCallerIdentity and uses the IRSA chain.
func TestEKSConnectWithoutAssumeRoleUsesAmbientCredentials(t *testing.T) {
	t.Parallel()

	stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa"})
	if _, err := resolveAuth(context.Background(), func(string) string { return "" },
		eksTarget("ops-qa-1", "ops-qa", ""), stub.deps()); err != nil {
		t.Fatalf("resolveAuth() error = %v", err)
	}
	if len(stub.assumeForms) != 0 || len(stub.identityKeys) != 0 {
		t.Fatalf("ambient path called STS: assume=%d identity=%d", len(stub.assumeForms), len(stub.identityKeys))
	}
	if got := stub.describeKeys; len(got) != 1 || got[0] != ambientAccessID {
		t.Fatalf("DescribeCluster keys = %v, want the ambient credentials", got)
	}
}

// TestEKSConnectFailsClosedPerStage proves each failure is a typed
// *EKSAuthError naming the failed stage, with the cause wrapped, and that none
// of them echoes the external ID.
func TestEKSConnectFailsClosedPerStage(t *testing.T) {
	t.Parallel()

	tooShortCA := "AAAA"
	cases := []struct {
		name    string
		cluster *stubCluster
		mutate  func(*awsK8sStub)
		target  kuberneteslive.ClusterTarget
		stage   EKSAuthStage
	}{
		{name: "assume denied", cluster: &stubCluster{name: "ops-qa", denyAssume: true}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageAssumeRole},
		{name: "wrong caller account", cluster: &stubCluster{name: "ops-qa"}, mutate: func(s *awsK8sStub) { s.callerAccountOverride = ambientAccount }, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageVerifyIdentity},
		{name: "cluster not found", cluster: &stubCluster{name: "other"}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageDescribeCluster},
		{name: "cluster name mismatch", cluster: &stubCluster{name: "ops-qa", describeName: "someone-else"}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageValidateCluster},
		{name: "http endpoint", cluster: &stubCluster{name: "ops-qa", endpoint: "http://cluster.example"}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageValidateCluster},
		{name: "blank endpoint", cluster: &stubCluster{name: "ops-qa", endpoint: " "}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageValidateCluster},
		{name: "ca not base64", cluster: &stubCluster{name: "ops-qa", caData: ptr("***not base64***")}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageValidateCluster},
		{name: "ca not pem", cluster: &stubCluster{name: "ops-qa", caData: &tooShortCA}, target: eksTarget("c", "ops-qa", testRoleARN), stage: EKSStageValidateCluster},
		{name: "role ARN not a role", cluster: &stubCluster{name: "ops-qa"}, target: eksTarget("c", "ops-qa", "arn:aws:iam::111122223333:user/bob"), stage: EKSStageAssumeRole},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub := newAWSK8sStub(t, tc.cluster)
			if tc.mutate != nil {
				tc.mutate(stub)
			}
			_, err := resolveAuth(context.Background(), func(string) string { return "" }, tc.target, stub.deps())
			var authErr *EKSAuthError
			if !errors.As(err, &authErr) {
				t.Fatalf("resolveAuth() error = %v, want *EKSAuthError", err)
			}
			if authErr.Stage != tc.stage {
				t.Fatalf("stage = %q, want %q (err: %v)", authErr.Stage, tc.stage, err)
			}
			if authErr.Unwrap() == nil {
				t.Fatal("EKSAuthError does not wrap its cause")
			}
			if strings.Contains(err.Error(), testExternalID) {
				t.Fatalf("error leaks the external ID: %v", err)
			}
		})
	}
}

func ptr(s string) *string { return &s }

// TestEKSWrongAccountStopsBeforeDescribe proves the identity check fails at
// verify_identity with the assumed role named before DescribeCluster can run
// with credentials from the wrong account.
func TestEKSWrongAccountStopsBeforeDescribe(t *testing.T) {
	t.Parallel()

	stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa"})
	stub.callerAccountOverride = ambientAccount
	_, err := resolveAuth(context.Background(), func(string) string { return "" },
		eksTarget("c", "ops-qa", testRoleARN), stub.deps())
	if err == nil || !strings.Contains(err.Error(), testRoleARN) {
		t.Fatalf("resolveAuth() error = %v, want it to name the assumed role", err)
	}
	if len(stub.describeKeys) != 0 {
		t.Fatalf("DescribeCluster ran %d times with a wrong-account session", len(stub.describeKeys))
	}
}

// TestEKSFactoryNeverFallsBackToAmbientKubernetesAuth proves an EKS target
// that fails to assume or describe returns the error even when a working
// KUBECONFIG is present: it never silently reads some other cluster.
func TestEKSFactoryNeverFallsBackToAmbientKubernetesAuth(t *testing.T) {
	t.Parallel()

	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- cluster:\n    server: https://127.0.0.1:1\n  name: test\ncontexts:\n- context:\n    cluster: test\n    user: test\n  name: test\ncurrent-context: test\nusers:\n- name: test\n  user:\n    token: REDACTED\n"
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa", denyAssume: true})
	getenv := func(key string) string {
		if key == "KUBECONFIG" {
			return path
		}
		return ""
	}
	factory := DefaultFactory(getenv, withEKSDeps(stub.deps()), WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	client, err := factory.Client(context.Background(), eksTarget("c", "ops-qa", testRoleARN))
	if err == nil || client != nil {
		t.Fatalf("Client() = (%v, %v), want an error and no client", client, err)
	}
	var authErr *EKSAuthError
	if !errors.As(err, &authErr) {
		t.Fatalf("Client() error = %v, want it to wrap *EKSAuthError", err)
	}
}

// TestEKSFactoryLeavesNonEKSTargetsOnEnvironmentAuth proves a target without an
// eks block still resolves from KUBECONFIG exactly as before.
func TestEKSFactoryLeavesNonEKSTargetsOnEnvironmentAuth(t *testing.T) {
	t.Parallel()

	auth, err := resolveAuth(context.Background(), func(key string) string {
		if key == "KUBECONFIG" {
			return "/some/kubeconfig"
		}
		return ""
	}, kuberneteslive.ClusterTarget{ClusterID: "ops-qa"}, defaultEKSDeps())
	if err != nil {
		t.Fatalf("resolveAuth() error = %v", err)
	}
	if auth.Mode != AuthModeKubeconfig || auth.KubeconfigPath != "/some/kubeconfig" {
		t.Fatalf("auth = %+v, want the unchanged kubeconfig mode", auth)
	}
}

// TestEKSFactoryReportsAHandBuiltTargetWithoutAnAWSBlock proves a target built
// in code with an eks block but no aws block returns the typed config error
// instead of panicking while it is logged: ClusterTarget is exported, so the
// config decoder is not the only way to build one.
func TestEKSFactoryReportsAHandBuiltTargetWithoutAnAWSBlock(t *testing.T) {
	t.Parallel()

	factory := DefaultFactory(func(string) string { return "" },
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	_, err := factory.Client(context.Background(), kuberneteslive.ClusterTarget{
		ClusterID: "c", EKS: &kuberneteslive.EKSTarget{ClusterName: "ops-qa"},
	})
	var authErr *EKSAuthError
	if !errors.As(err, &authErr) || authErr.Stage != EKSStageConfig {
		t.Fatalf("Client() error = %v, want a config-stage EKSAuthError", err)
	}
}

// TestEKSFactoryReportsAHandBuiltTargetWithoutAnEKSBlock proves the symmetric
// guard for programmatic callers: a hand-built target carrying an aws block
// without an eks block fails closed with a config-stage EKSAuthError and logs
// the failure instead of silently falling back to KUBECONFIG or in-cluster auth.
func TestEKSFactoryReportsAHandBuiltTargetWithoutAnEKSBlock(t *testing.T) {
	t.Parallel()

	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- cluster:\n    server: https://127.0.0.1:1\n  name: test\ncontexts:\n- context:\n    cluster: test\n    user: test\n  name: test\ncurrent-context: test\nusers:\n- name: test\n  user:\n    token: REDACTED\n"
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(key string) string {
		if key == "KUBECONFIG" {
			return path
		}
		return ""
	}
	var logs bytes.Buffer
	factory := DefaultFactory(getenv, WithLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	client, err := factory.Client(context.Background(), kuberneteslive.ClusterTarget{
		ClusterID: "c", AWS: &kuberneteslive.AWSTarget{Region: "us-east-1"},
	})
	if client != nil {
		t.Fatalf("Client() = %v, want nil client when aws is set without eks", client)
	}
	var authErr *EKSAuthError
	if !errors.As(err, &authErr) || authErr.Stage != EKSStageConfig {
		t.Fatalf("Client() error = %v, want a config-stage EKSAuthError", err)
	}
	logged := logs.String()
	if !strings.Contains(logged, `"eks_auth_stage":"config"`) ||
		!strings.Contains(logged, `"cluster_id":"c"`) ||
		!strings.Contains(logged, `"aws_region":"us-east-1"`) {
		t.Fatalf("failure log = %s, want config-stage JSON log for cluster c in us-east-1", logged)
	}
}
