package pnpminstall

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitPNPMDistributionResolvesActualBuildpackRelativeFileMirror(t *testing.T) {
	root := t.TempDir()
	cnb := filepath.Join(root, "cnb", "buildpacks", "pnpm", "1.0")
	resource := filepath.Join(root, "resources", "pnpm", "-", "pnpm-10.0.0.tgz")
	for _, dir := range []string{cnb, filepath.Dir(resource)} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	payload := []byte("actual offline artifact bytes")
	sum := sha512.Sum512(payload)
	distribution := pnpmDistribution{Version: "10.0.0", URI: "https://registry.npmjs.org/pnpm/-/pnpm-10.0.0.tgz", Checksum: "sha512:" + hex.EncodeToString(sum[:])}
	if err := os.WriteFile(resource, payload, 0644); err != nil {
		t.Fatal(err)
	}
	for _, mirror := range []string{"file://../../../../resources", "file://" + filepath.Join(root, "resources")} {
		t.Setenv("BP_DEPENDENCY_MIRROR", mirror)
		path, cleanup, err := fetchPNPMDistribution(cnb, distribution, "", defaultPNPMTransport{})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, payload) {
			t.Fatal("verified distribution content changed")
		}
		cleanup()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("temporary distribution was not removed")
		}
	}
	if err := os.WriteFile(resource, []byte("tampered"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fetchPNPMDistribution(cnb, distribution, "", defaultPNPMTransport{}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered offline artifact was not rejected: %v", err)
	}
}

func TestUnitPNPMMetadataPartialUnsupportedOrInconsistentIsRejected(t *testing.T) {
	t.Setenv("CNB_TARGET_OS", "linux")
	t.Setenv("CNB_TARGET_ARCH", "amd64")
	for _, metadata := range []string{
		"[metadata.default-versions]\npnpm='10.0.0'\n",
		"[metadata.default-versions]\npnpm='10.0.0'\n[[metadata.dependencies]]\nid='pnpm'\nversion='9.0.0'\nuri='https://registry.npmjs.org/pnpm/-/pnpm-9.0.0.tgz'\nchecksum='sha512:" + strings.Repeat("a", 128) + "'\ntargets=[{os='linux',arch='amd64'}]\n",
		"[metadata.default-versions]\npnpm='10.0.0'\n[[metadata.dependencies]]\nid='pnpm'\nversion='10.0.0'\nuri='https://registry.npmjs.org/pnpm/-/pnpm-10.0.0.tgz'\nchecksum='sha512:" + strings.Repeat("a", 128) + "'\ntargets=[{os='linux',arch='arm64'}]\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "buildpack.toml"), []byte(metadata), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadPNPMDistribution(dir); err == nil {
			t.Fatal("invalid or unavailable configured distribution was accepted")
		}
	}
	if distribution, err := loadPNPMDistribution(t.TempDir()); err != nil || distribution != nil {
		t.Fatalf("legacy no-metadata compatibility changed: %v %v", distribution, err)
	}
}

func TestUnitPNPMCorepackIntegrityIsRetainedAndValidated(t *testing.T) {
	payload := []byte("matching corepack archive")
	sum := sha512.Sum512(payload)
	encoded := hex.EncodeToString(sum[:])
	version, checksum, err := pnpmRequest("10.0.0+sha512." + encoded)
	if err != nil || version != "10.0.0" || checksum != "sha512:"+encoded {
		t.Fatalf("integrity request was discarded: %s %s %v", version, checksum, err)
	}
	if _, _, err := pnpmRequest("10.0.0+sha512.invalid"); err == nil {
		t.Fatal("invalid integrity was accepted")
	}
}
