package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const maxDownloadBytes = 128 << 20

// ArtifactCache downloads pinned remote artifacts into a local directory and
// reuses them whenever their SHA256 digest matches.
type ArtifactCache struct {
	Dir    string
	Client *http.Client
}

func NewArtifactCache(dir string) *ArtifactCache {
	return &ArtifactCache{
		Dir: dir,
		Client: &http.Client{
			Timeout: 3 * time.Minute,
		},
	}
}

// Fetch returns the local file path of filename, downloading and verifying it
// against wantSHA256 if not already cached.
func (c *ArtifactCache) Fetch(ctx context.Context, filename, url, wantSHA256 string) (string, error) {
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return "", fmt.Errorf("create cache dir: %w", err)
	}
	dst := filepath.Join(c.Dir, filename)

	if sum, err := fileSHA256(dst); err == nil && sum == wantSHA256 {
		return dst, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "easytier-monitor-release-builder")

	resp, err := c.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %s", url, resp.Status)
	}

	tmp, err := os.CreateTemp(c.Dir, ".dl-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	h := sha256.New()
	limited := io.LimitReader(resp.Body, maxDownloadBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, h), limited)
	if closeErr := tmp.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return "", fmt.Errorf("write %s: %w", filename, err)
	}
	if written > maxDownloadBytes {
		return "", fmt.Errorf("download %s exceeds %d MiB limit", filename, maxDownloadBytes>>20)
	}

	got := hex.EncodeToString(h.Sum(nil))
	if got != wantSHA256 {
		return "", fmt.Errorf("SHA256 mismatch for %s: got %s, want %s", filename, got, wantSHA256)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", fmt.Errorf("commit cached %s: %w", filename, err)
	}
	return dst, nil
}

func readVerifiedFile(path, wantSHA256 string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	// Normalize CRLF in case Windows core.autocrlf=true converted checked-out text files.
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if wantSHA256 != "" && got != wantSHA256 {
		return nil, fmt.Errorf("SHA256 mismatch for %s: got %s, want %s", path, got, wantSHA256)
	}
	return data, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".stage-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Chmod(perm), tmp.Close()); err == nil {
		err = os.Rename(tmpPath, dst)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
