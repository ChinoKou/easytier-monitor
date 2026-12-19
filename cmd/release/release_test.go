package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/ChinoKou/easytier-monitor/internal/config"
)

func TestSelectTargets(t *testing.T) {
	all, err := SelectTargets("all")
	if err != nil || len(all) != 3 {
		t.Fatalf("SelectTargets(all) = %v, %v", all, err)
	}
	sub, err := SelectTargets("linux/amd64, windows/amd64, linux/amd64")
	if err != nil || len(sub) != 2 {
		t.Fatalf("SelectTargets dedup failed: %v, %v", sub, err)
	}
	if _, err := SelectTargets("darwin/arm64"); err == nil {
		t.Fatalf("expected error for unsupported target")
	}
}

func TestStageConfigAndLicensesAndArchives(t *testing.T) {
	// Run from repo root so relative LICENSE and third_party paths resolve.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(origWD, "..", ".."))
	if err := os.Chdir(repoRoot); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	b, err := NewBuilder(BuildOptions{Version: "v1.0.0"})
	if err != nil {
		t.Fatalf("NewBuilder failed: %v", err)
	}

	stageDir := t.TempDir()
	if err := b.stageConfigAndLicenses(stageDir); err != nil {
		t.Fatalf("stageConfigAndLicenses failed: %v", err)
	}
	// Add dummy binaries to verify archive permissions & paths.
	if err := os.WriteFile(filepath.Join(stageDir, "easytier-monitor"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stageDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "bin", "easytier-core"), []byte("core"), 0o755); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	tarPath, err := writeBundle(stageDir, filepath.Join(outDir, "test_linux"), false)
	if err != nil {
		t.Fatalf("writeBundle tar.gz failed: %v", err)
	}
	zipPath, err := writeBundle(stageDir, filepath.Join(outDir, "test_win"), true)
	if err != nil {
		t.Fatalf("writeBundle zip failed: %v", err)
	}

	tarEntries := readTarEntries(t, tarPath)
	for _, want := range []string{
		"easytier-monitor/config.toml",
		"easytier-monitor/LICENSE",
		"easytier-monitor/licenses/EasyTier/COPYING.LESSER",
		"easytier-monitor/licenses/EasyTier/COPYING",
		"easytier-monitor/licenses/EasyTier/SOURCE.txt",
		"easytier-monitor/easytier-monitor",
		"easytier-monitor/bin/easytier-core",
	} {
		if _, ok := tarEntries[want]; !ok {
			t.Errorf("tar.gz missing entry %q", want)
		}
	}

	// Verify the bundled config.toml parses strictly into config.Config.
	cfg := config.Defaults()
	dec := toml.NewDecoder(bytes.NewReader(tarEntries["easytier-monitor/config.toml"]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("bundled config.toml failed strict TOML decode: %v", err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	foundConfig := false
	for _, f := range zr.File {
		if f.Name == "easytier-monitor/config.toml" {
			foundConfig = true
		}
	}
	if !foundConfig {
		t.Fatalf("zip missing easytier-monitor/config.toml")
	}
}

func readTarEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	out := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = data
	}
	return out
}
