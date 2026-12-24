// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
)

const goodImage = "ghcr.io/eshu-hq/eshu-collector-kubernetes-live@sha256:" +
	"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeFile(t *testing.T, path string, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// TestSeedWritesBinaryAndManifestAndIsIdempotent pins the shared SDK install
// the seed subcommand runs: both files land with their modes, stale files are
// replaced, and a re-run converges on the same state.
func TestSeedWritesBinaryAndManifestAndIsIdempotent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	executable := filepath.Join(dir, "self")
	writeFile(t, executable, "binary-bytes-v1", 0o600)
	dest := filepath.Join(dir, "nested", "component")
	manifest := []byte("kind: ComponentPackage\n")
	install := sdkseed.Options{Dest: dest, ExecutablePath: executable, Manifest: manifest}

	report, err := sdkseed.Install(install)
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	sum := sha256.Sum256([]byte("binary-bytes-v1"))
	if report.BinarySHA256 != hex.EncodeToString(sum[:]) || !report.BinaryChanged || !report.ManifestChanged {
		t.Fatalf("report = %+v", report)
	}
	assertSeeded(t, dest, "binary-bytes-v1", string(manifest))

	// A second run, and a run over stale files, converges on the same state.
	writeFile(t, filepath.Join(dest, "collector"), "stale", 0o600)
	writeFile(t, filepath.Join(dest, "manifest.yaml"), "stale", 0o600)
	for range 2 {
		if _, err := sdkseed.Install(install); err != nil {
			t.Fatalf("re-seed error = %v", err)
		}
		assertSeeded(t, dest, "binary-bytes-v1", string(manifest))
	}
	again, err := sdkseed.Install(install)
	if err != nil || again.BinaryChanged || again.ManifestChanged {
		t.Fatalf("unchanged re-run report = %+v, error = %v, want both unchanged", again, err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("destination holds %d entries, want exactly collector and manifest.yaml", len(entries))
	}
}

func assertSeeded(t *testing.T, dest string, binary string, manifest string) {
	t.Helper()
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	// The SDK creates the directory 0755 so a runtime UID that differs from
	// the seeder's can traverse it across a volume handoff.
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("destination mode = %v, want 0755", info.Mode().Perm())
	}
	info, err = os.Stat(filepath.Join(dest, "collector"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode = %v, want 0755", info.Mode().Perm())
	}
	got, err := os.ReadFile(filepath.Join(dest, "collector"))
	if err != nil || string(got) != binary {
		t.Fatalf("binary content = %q (err %v)", got, err)
	}
	info, err = os.Stat(filepath.Join(dest, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("manifest mode = %v, want 0644", info.Mode().Perm())
	}
	got, err = os.ReadFile(filepath.Join(dest, "manifest.yaml"))
	if err != nil || string(got) != manifest {
		t.Fatalf("manifest content = %q (err %v)", got, err)
	}
}

func TestSeedRefusesBadInput(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	executable := filepath.Join(dir, "self")
	writeFile(t, executable, "x", 0o600)
	if _, err := sdkseed.Install(sdkseed.Options{Dest: "  ", ExecutablePath: executable}); err == nil {
		t.Error("Install() with no destination error = nil")
	}
	if _, err := sdkseed.Install(sdkseed.Options{Dest: filepath.Join(dir, "d"), ExecutablePath: filepath.Join(dir, "missing")}); err == nil {
		t.Error("Install() with a missing executable error = nil")
	}
	blocker := filepath.Join(dir, "file")
	writeFile(t, blocker, "x", 0o600)
	if _, err := sdkseed.Install(sdkseed.Options{Dest: filepath.Join(blocker, "sub"), ExecutablePath: executable}); err == nil {
		t.Error("Install() under a regular file error = nil")
	}
	if _, err := sdkseed.Install(sdkseed.Options{Dest: t.TempDir(), ExecutablePath: t.TempDir()}); err == nil {
		t.Error("Install() with a directory as the executable error = nil")
	}
}

func TestManifestForStampsOnlyADigestPinnedImage(t *testing.T) {
	t.Parallel()

	got, err := sdkseed.ManifestFor(collector.ManifestYAML, goodImage)
	if err != nil {
		t.Fatalf("ManifestFor() error = %v", err)
	}
	if !bytes.Contains(got, []byte("image: "+goodImage+"\n")) {
		t.Fatalf("stamped manifest lacks the image:\n%s", got)
	}
	if _, err := sdkseed.ManifestFor(collector.ManifestYAML, "ghcr.io/eshu-hq/x:latest"); !errors.Is(err, sdkseed.ErrInvalidImageRef) {
		t.Errorf("ManifestFor(tag) error = %v, want ErrInvalidImageRef", err)
	}
}

// TestRunSeedRejectsBadFlags proves flag misuse exits before any file is
// written, and surfaces the SDK's usage sentinel.
func TestRunSeedRejectsBadFlags(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	if err := runSeed([]string{"--bogus"}, &stdout, nil); !errors.Is(err, sdkseed.ErrUsage) {
		t.Errorf("runSeed(--bogus) error = %v, want ErrUsage", err)
	}
	if err := runSeed([]string{"extra"}, &stdout, nil); !errors.Is(err, sdkseed.ErrUsage) {
		t.Errorf("runSeed(positional) error = %v, want ErrUsage", err)
	}
	if err := runSeed(nil, &stdout, nil); !errors.Is(err, sdkseed.ErrUsage) {
		t.Errorf("runSeed(no --dest) error = %v, want ErrUsage", err)
	}
}

// TestSelectImageRefPrefersTheFlagThenTheEnvironment proves the stamp source
// order and the single-newline trim on each source.
func TestSelectImageRefPrefersTheFlagThenTheEnvironment(t *testing.T) {
	t.Parallel()

	if got := sdkseed.SelectImageRef("flag-ref\n", "env-ref"); got != "flag-ref" {
		t.Fatalf("flag source = %q, want the trimmed flag", got)
	}
	if got := sdkseed.SelectImageRef("\n", "env-ref\n"); got != "env-ref" {
		t.Fatalf("env source = %q, want the trimmed environment", got)
	}
	if got := sdkseed.SelectImageRef("", ""); got != "" {
		t.Fatalf("unset sources = %q, want empty", got)
	}
}

// TestManifestForRequiresExactlyOneArtifactImage proves a stamp is never
// dropped onto a manifest with zero (or two) artifact entries.
func TestManifestForRequiresExactlyOneArtifactImage(t *testing.T) {
	t.Parallel()

	if _, err := sdkseed.ManifestFor([]byte("kind: ComponentPackage\n"), goodImage); !errors.Is(err, sdkseed.ErrManifestImage) {
		t.Errorf("ManifestFor(no artifact) error = %v, want ErrManifestImage", err)
	}
	two := []byte("a:\n  image: one\nb:\n  image: two\n")
	if _, err := sdkseed.ManifestFor(two, goodImage); !errors.Is(err, sdkseed.ErrManifestImage) {
		t.Errorf("ManifestFor(two artifacts) error = %v, want ErrManifestImage", err)
	}
}

// TestRunSeedReportsStdoutWriteFailure proves a failing stdout surfaces as an
// error after the install, not as a silent success, and that the error never
// echoes the image reference.
func TestRunSeedReportsStdoutWriteFailure(t *testing.T) {
	t.Parallel()

	dest := t.TempDir()
	err := runSeed([]string{"--dest", dest, "--image-ref", goodImage}, errWriter{}, nil)
	if err == nil {
		t.Fatal("runSeed with a failing stdout succeeded")
	}
	if strings.Contains(err.Error(), goodImage) {
		t.Fatalf("error echoes the image reference: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "manifest.yaml")); statErr != nil {
		t.Fatalf("install did not complete before the report write: %v", statErr)
	}
}
