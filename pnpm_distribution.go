package pnpminstall

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Masterminds/semver/v3"
)

// PNPMTransport allows checksum verification to be tested without network I/O.
type PNPMTransport interface {
	Drop(root, uri string) (io.ReadCloser, error)
}

type pnpmDistribution struct{ Version, URI, Checksum string }

type defaultPNPMTransport struct{}

func (defaultPNPMTransport) Drop(root, uri string) (io.ReadCloser, error) {
	if strings.HasPrefix(uri, "file://") {
		path := strings.TrimPrefix(uri, "file://")
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		return os.Open(filepath.Clean(path))
	}
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("pnpm download requires HTTPS without credentials or query")
	}
	client := &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.Scheme != "https" || req.URL.User != nil {
			return fmt.Errorf("unsafe pnpm redirect")
		}
		return nil
	}}
	response, err := client.Get(uri)
	if err != nil {
		return nil, fmt.Errorf("pnpm distribution request failed")
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, fmt.Errorf("pnpm distribution returned HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

func checksumHash(checksum string) (hash.Hash, string, error) {
	algorithm, encoded, ok := strings.Cut(checksum, ":")
	var digest hash.Hash
	switch algorithm {
	case "sha224":
		digest = sha256.New224()
	case "sha256":
		digest = sha256.New()
	case "sha384":
		digest = sha512.New384()
	case "sha512":
		digest = sha512.New()
	default:
		return nil, "", fmt.Errorf("unsupported pnpm checksum algorithm")
	}
	bytes, err := hex.DecodeString(encoded)
	if !ok || err != nil || len(bytes) != digest.Size() {
		return nil, "", fmt.Errorf("invalid pnpm checksum")
	}
	return digest, strings.ToLower(encoded), nil
}

func loadPNPMDistribution(directory string) (*pnpmDistribution, error) {
	var config struct {
		Metadata struct {
			DefaultVersions map[string]string `toml:"default-versions"`
			Dependencies    []struct {
				ID, Version, URI, Checksum string
				Targets                    []struct{ OS, Arch string }
			}
		}
	}
	_, err := toml.DecodeFile(filepath.Join(directory, "buildpack.toml"), &config)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pnpm distribution metadata: %w", err)
	}
	expected := config.Metadata.DefaultVersions["pnpm"]
	var selected *pnpmDistribution
	count := 0
	for _, dependency := range config.Metadata.Dependencies {
		if dependency.ID != "pnpm" {
			continue
		}
		count++
		if count > 1 {
			return nil, fmt.Errorf("pnpm distribution metadata must be unique")
		}
		parsed, err := semver.StrictNewVersion(dependency.Version)
		uri, uriErr := url.Parse(dependency.URI)
		if err != nil || parsed.String() != dependency.Version || dependency.Version != expected || uriErr != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" {
			return nil, fmt.Errorf("invalid pnpm distribution metadata")
		}
		if _, _, err = checksumHash(dependency.Checksum); err != nil {
			return nil, err
		}
		targetOS, targetArch := os.Getenv("CNB_TARGET_OS"), os.Getenv("CNB_TARGET_ARCH")
		if targetOS == "" {
			targetOS = runtime.GOOS
		}
		if targetArch == "" {
			targetArch = runtime.GOARCH
		}
		available := false
		for _, target := range dependency.Targets {
			if target.OS == targetOS && target.Arch == targetArch {
				available = true
			}
		}
		if !available {
			return nil, fmt.Errorf("pnpm distribution does not support target %s/%s", targetOS, targetArch)
		}
		selected = &pnpmDistribution{Version: dependency.Version, URI: dependency.URI, Checksum: dependency.Checksum}
	}
	if expected != "" && selected == nil {
		return nil, fmt.Errorf("pnpm default has no verified distribution metadata")
	}
	return selected, nil
}

func fetchPNPMDistribution(directory string, distribution pnpmDistribution, extraChecksum string, transport PNPMTransport) (string, func(), error) {
	uri := distribution.URI
	if mirror := os.Getenv("BP_DEPENDENCY_MIRROR"); mirror != "" {
		parsed, err := url.Parse(mirror)
		original, _ := url.Parse(uri)
		if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "file") {
			return "", nil, fmt.Errorf("invalid pnpm dependency mirror")
		}
		uri = strings.TrimRight(mirror, "/") + original.EscapedPath()
	}
	digest, expected, err := checksumHash(distribution.Checksum)
	if err != nil {
		return "", nil, err
	}
	var extra hash.Hash
	var extraExpected string
	if extraChecksum != "" {
		extra, extraExpected, err = checksumHash(extraChecksum)
		if err != nil {
			return "", nil, err
		}
	}
	stream, err := transport.Drop(directory, uri)
	if err != nil {
		return "", nil, err
	}
	defer stream.Close()
	file, err := os.CreateTemp("", "pnpm-distribution-*.tgz")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(file.Name()) }
	writers := []io.Writer{file, digest}
	if extra != nil {
		writers = append(writers, extra)
	}
	const limit = 64 * 1024 * 1024
	size, copyErr := io.Copy(io.MultiWriter(writers...), io.LimitReader(stream, limit+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || size > limit {
		cleanup()
		return "", nil, fmt.Errorf("pnpm distribution could not be downloaded within size limit")
	}
	if hex.EncodeToString(digest.Sum(nil)) != expected || (extra != nil && hex.EncodeToString(extra.Sum(nil)) != extraExpected) {
		cleanup()
		return "", nil, fmt.Errorf("pnpm distribution checksum mismatch")
	}
	return file.Name(), cleanup, nil
}

func pnpmRequest(request string) (string, string, error) {
	if before, after, ok := strings.Cut(request, "+sha"); ok {
		algorithm, hash, valid := strings.Cut("sha"+after, ".")
		if !valid {
			return "", "", fmt.Errorf("invalid integrity-qualified pnpm version")
		}
		checksum := algorithm + ":" + hash
		if _, _, err := checksumHash(checksum); err != nil {
			return "", "", err
		}
		if _, err := semver.StrictNewVersion(before); err != nil {
			return "", "", fmt.Errorf("integrity-qualified pnpm version must be exact")
		}
		return before, checksum, nil
	}
	return request, "", nil
}
