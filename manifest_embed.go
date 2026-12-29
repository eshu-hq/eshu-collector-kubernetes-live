// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	_ "embed"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// ManifestYAML is the component manifest shipped with this binary. The seed
// subcommand writes it next to the binary so an init container can hand the
// host a matching manifest without a shell or the repository checkout.
//
//go:embed manifest.yaml
var ManifestYAML []byte

var (
	componentVersionOnce sync.Once
	componentVersionVal  string
)

// ComponentVersion returns metadata.version from the embedded manifest.yaml.
func ComponentVersion() string {
	componentVersionOnce.Do(func() {
		var doc struct {
			Metadata struct {
				Version string `yaml:"version"`
			} `yaml:"metadata"`
		}
		if err := yaml.Unmarshal(ManifestYAML, &doc); err == nil {
			componentVersionVal = strings.TrimSpace(doc.Metadata.Version)
		}
	})
	return componentVersionVal
}
