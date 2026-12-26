// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import "testing"

func TestClusterTargetCarriesOptionalAWSEKSFields(t *testing.T) {
	t.Parallel()

	target := ClusterTarget{
		ClusterID: "ops-qa",
		AWS: &AWSTarget{
			Region: "us-east-1",
			AssumeRole: &AWSAssumeRole{
				Mode:       "central_assume_role",
				RoleARN:    "arn:aws:iam::111122223333:role/collector",
				ExternalID: "eshu-ops-qa-collector",
			},
		},
		EKS: &EKSTarget{
			ClusterName: "ops-qa",
		},
	}

	if target.AWS == nil || target.AWS.Region != "us-east-1" {
		t.Fatalf("AWS = %+v, want region us-east-1", target.AWS)
	}
	if target.AWS.AssumeRole == nil || target.AWS.AssumeRole.Mode != "central_assume_role" {
		t.Fatalf("AssumeRole = %+v, want central_assume_role", target.AWS.AssumeRole)
	}
	if target.EKS == nil || target.EKS.ClusterName != "ops-qa" {
		t.Fatalf("EKS = %+v, want cluster ops-qa", target.EKS)
	}

	var plain ClusterTarget
	if plain.AWS != nil || plain.EKS != nil {
		t.Fatalf("zero-value ClusterTarget must leave AWS and EKS nil: %+v", plain)
	}
}
