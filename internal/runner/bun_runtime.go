package runner

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const defaultBunReleaseBaseURL = "https://github.com/oven-sh/bun/releases/latest/download"

// BunRuntimeInfo describes a discovered or installed Bun binary.
type BunRuntimeInfo struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// DetectBunRuntimes scans PATH, common system bin directories, and <dataDir>/bin for bun executables.
func DetectBunRuntimes(dataDir string) []BunRuntimeInfo {
	var candidates []string
	if strings.TrimSpace(dataDir) != "" {
		candidates = append(candidates, filepath.Join(dataDir, "bin", "bun"))
	}
	if p, err := exec.LookPath("bun"); err == nil && p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates,
		"/usr/local/bin/bun",
		"/usr/bin/bun",
		"/root/.bun/bin/bun",
	)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".bun", "bin", "bun"))
	}

	seen := make(map[string]struct{})
	var out []BunRuntimeInfo
	for _, raw := range candidates {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			abs = filepath.Clean(raw)
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}

		ver, err := ProbeBunVersion(abs)
		if err != nil {
			continue
		}
		out = append(out, BunRuntimeInfo{
			Path:    abs,
			Version: ver,
		})
	}
	return out
}

// ProbeBunVersion verifies that path points to a runnable bun binary and returns its version string.
func ProbeBunVersion(bunPath string) (string, error) {
	p := strings.TrimSpace(bunPath)
	if p == "" {
		return "", errors.New("bun path is empty")
	}
	resolved, err := exec.LookPath(p)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", resolved)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, resolved, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("run %s --version: %w", resolved, err)
	}
	ver := strings.TrimSpace(string(out))
	if ver == "" {
		return "", fmt.Errorf("%s --version returned empty output", resolved)
	}
	return ver, nil
}

// ResolveBunBinary returns the configured bun binary path or falls back to auto-detection.
func ResolveBunBinary(configuredPath, dataDir string) (string, error) {
	if p := strings.TrimSpace(configuredPath); p != "" {
		resolved, err := exec.LookPath(p)
		if err != nil {
			return "", fmt.Errorf("configured bun_path %q not found: %w", p, err)
		}
		if _, err := ProbeBunVersion(resolved); err != nil {
			return "", fmt.Errorf("configured bun_path %q is not runnable: %w", p, err)
		}
		return resolved, nil
	}
	detected := DetectBunRuntimes(dataDir)
	if len(detected) > 0 {
		return detected[0].Path, nil
	}
	return "", errors.New("full_runtime requires Bun runtime; please configure or download Bun in Settings")
}

// IsMuslLinux reports whether the current Linux host uses musl libc (e.g. Alpine).
func IsMuslLinux() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return true
	}
	matches, err := filepath.Glob("/lib/ld-musl-*.so.1")
	return err == nil && len(matches) > 0
}

// BunReleaseAssetName returns the GitHub release zip filename for the given OS/arch/libc.
func BunReleaseAssetName(goos, goarch string, isMusl bool) (string, error) {
	var arch string
	switch goarch {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "aarch64"
	default:
		return "", fmt.Errorf("unsupported architecture for bun: %s", goarch)
	}

	switch goos {
	case "linux":
		if isMusl {
			return fmt.Sprintf("bun-linux-%s-musl.zip", arch), nil
		}
		return fmt.Sprintf("bun-linux-%s.zip", arch), nil
	case "darwin":
		return fmt.Sprintf("bun-darwin-%s.zip", arch), nil
	default:
		return "", fmt.Errorf("unsupported OS for bun: %s", goos)
	}
}

// DownloadBun downloads the latest Bun release from GitHub Releases (or baseURL if non-empty),
// extracts the bun binary, and installs it into /usr/local/bin/bun (falling back to <dataDir>/bin/bun
// if /usr/local/bin is not writable).
func DownloadBun(ctx context.Context, dataDir, baseURL string) (BunRuntimeInfo, error) {
	asset, err := BunReleaseAssetName(runtime.GOOS, runtime.GOARCH, IsMuslLinux())
	if err != nil {
		return BunRuntimeInfo{}, err
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultBunReleaseBaseURL
	}
	downloadURL := strings.TrimRight(baseURL, "/") + "/" + asset

	dlCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return BunRuntimeInfo{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return BunRuntimeInfo{}, fmt.Errorf("download bun from %s: %w", downloadURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return BunRuntimeInfo{}, fmt.Errorf("download bun failed: HTTP %d from %s", resp.StatusCode, downloadURL)
	}

	tmpZip, err := os.CreateTemp("", "qdgo-bun-*.zip")
	if err != nil {
		return BunRuntimeInfo{}, err
	}
	tmpZipPath := tmpZip.Name()
	defer func() {
		_ = tmpZip.Close()
		_ = os.Remove(tmpZipPath)
	}()

	const maxBunZipBytes = 250 * 1024 * 1024 // 250 MiB safety limit
	n, err := io.Copy(tmpZip, io.LimitReader(resp.Body, maxBunZipBytes+1))
	if err != nil {
		return BunRuntimeInfo{}, fmt.Errorf("write bun archive: %w", err)
	}
	if n > maxBunZipBytes {
		return BunRuntimeInfo{}, errors.New("bun archive exceeds maximum size limit")
	}
	if err := tmpZip.Close(); err != nil {
		return BunRuntimeInfo{}, err
	}

	zr, err := zip.OpenReader(tmpZipPath)
	if err != nil {
		return BunRuntimeInfo{}, fmt.Errorf("open bun zip: %w", err)
	}
	defer zr.Close()

	var bunEntry *zip.File
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() && filepath.Base(f.Name) == "bun" {
			bunEntry = f
			break
		}
	}
	if bunEntry == nil {
		return BunRuntimeInfo{}, fmt.Errorf("bun binary not found inside %s", asset)
	}

	targetPaths := []string{"/usr/local/bin/bun"}
	if strings.TrimSpace(dataDir) != "" {
		targetPaths = append(targetPaths, filepath.Join(dataDir, "bin", "bun"))
	}

	var installedPath string
	var lastErr error
	for _, target := range targetPaths {
		if err := installBunFromZipEntry(bunEntry, target); err != nil {
			lastErr = err
			continue
		}
		installedPath = target
		break
	}
	if installedPath == "" {
		return BunRuntimeInfo{}, fmt.Errorf("install bun failed: %w", lastErr)
	}

	ver, err := ProbeBunVersion(installedPath)
	if err != nil {
		return BunRuntimeInfo{}, fmt.Errorf("installed bun at %s failed verification: %w", installedPath, err)
	}
	return BunRuntimeInfo{
		Path:    installedPath,
		Version: ver,
	}, nil
}

func installBunFromZipEntry(entry *zip.File, targetPath string) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	tmpFile, err := os.CreateTemp(dir, ".bun-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		_ = tmpFile.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, rc); err != nil {
		return err
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
