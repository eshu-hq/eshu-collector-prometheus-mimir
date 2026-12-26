// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"

	collector "github.com/eshu-hq/eshu-collector-prometheus-mimir"
)

func TestRunSeedStampsImageRef(t *testing.T) {
	dest := t.TempDir()
	ref := "ghcr.io/example/coll@sha256:" + strings.Repeat("a", 64)
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest, "--image-ref", ref},
		nil, &stdout, &stderr, noEnv); err != nil {
		t.Fatalf("seed failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "manifest.yaml"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if !strings.Contains(string(got), "image: "+ref) {
		t.Fatal("seeded manifest does not carry the stamped image reference")
	}
}

func TestRunSeedErrorsKeepSDKCauses(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want error
	}{
		{"missing dest", []string{"seed"}, sdkseed.ErrUsage},
		{"unknown flag", []string{"seed", "--bogus"}, sdkseed.ErrUsage},
		{"extra argument", []string{"seed", "--dest", "x", "stowaway"}, sdkseed.ErrUsage},
		{"bad image ref", []string{"seed", "--dest", "x", "--image-ref", "latest"}, sdkseed.ErrInvalidImageRef},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := run(context.Background(), tc.args, nil, &stdout, &stderr, noEnv)
			if !errors.Is(err, tc.want) {
				t.Fatalf("run() error = %v, want errors.Is %v", err, tc.want)
			}
		})
	}
}

func TestRunSeedWritesCollectorAndManifest(t *testing.T) {
	dest := t.TempDir()
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest},
		nil, &stdout, &stderr, noEnv); err != nil {
		t.Fatalf("seed failed: %v", err)
	}
	bin := filepath.Join(dest, "collector")
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("seed did not write collector: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("seeded collector mode = %v, want 0755", info.Mode())
	}
	// run() seeds from the current executable, so the staged bytes must
	// equal this test binary; a mode-only check would pass wrong bytes.
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatalf("read test binary: %v", err)
	}
	gotBin, err := os.ReadFile(bin)
	if err != nil {
		t.Fatalf("read staged collector: %v", err)
	}
	if !bytes.Equal(gotBin, want) {
		t.Fatal("staged collector bytes differ from the source binary")
	}
	got, err := os.ReadFile(filepath.Join(dest, "manifest.yaml"))
	if err != nil {
		t.Fatalf("seed did not write manifest.yaml: %v", err)
	}
	if string(got) != string(collector.ManifestYAML) {
		t.Fatal("seeded manifest.yaml differs from the embedded manifest")
	}
}

func TestRunSeedRequiresDest(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"seed"},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed without --dest must fail")
	}
}

func TestRunSeedRejectsExtraArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"seed", "--dest", t.TempDir(), "stowaway"},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed with an extra positional argument must fail")
	}
}

func TestRunSeedReseedEnforcesModes(t *testing.T) {
	dest := t.TempDir()
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest, "--image-ref", "ghcr.io/example/coll@sha256:" + strings.Repeat("0", 64)},
		nil, &stdout, &stderr, noEnv); err != nil {
		t.Fatalf("seed failed: %v", err)
	}
	// Corrupt the modes, then re-seed: the enforced 0755/0644 must come back.
	bin := filepath.Join(dest, "collector")
	man := filepath.Join(dest, "manifest.yaml")
	if err := os.Chmod(bin, 0o600); err != nil {
		t.Fatalf("chmod fixture: %v", err)
	}
	if err := os.Chmod(man, 0o600); err != nil {
		t.Fatalf("chmod fixture: %v", err)
	}
	stdout.Reset()
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest},
		nil, &stdout, &stderr, noEnv); err != nil {
		t.Fatalf("re-seed failed: %v", err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("re-seed left collector mode %v, want 0755", info.Mode())
	}
	if info, err := os.Stat(man); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("re-seed left manifest mode %v, want 0644", info.Mode())
	}
	if got := stdout.String(); !strings.Contains(got, "changed=true") {
		t.Fatalf("re-seed report = %q, want the corrected files reported changed", got)
	}
}

func TestRunSeedRejectsBadFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"seed", "--bogus"},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed with an unknown flag must fail")
	}
}

func TestRunSeedFailsWhenDestIsReadOnly(t *testing.T) {
	dest := t.TempDir()
	if err := os.Chmod(dest, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dest, 0o755) })
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed into a read-only dest must fail")
	}
}

func TestRunSeedFailsWhenManifestPathIsADirectory(t *testing.T) {
	dest := t.TempDir()
	// The collector binary writes first; a directory at the manifest path
	// fails only the manifest write.
	if err := os.Mkdir(filepath.Join(dest, "manifest.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", dest},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed with a directory at the manifest path must fail")
	}
}

func TestRunSeedFailsWhenDestIsAFile(t *testing.T) {
	f, err := os.CreateTemp("", "seed-dest")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(),
		[]string{"seed", "--dest", f.Name()},
		nil, &stdout, &stderr, noEnv); err == nil {
		t.Fatal("seed into a file path must fail")
	}
}
