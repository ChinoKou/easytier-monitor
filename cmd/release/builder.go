package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ChinoKou/easytier-monitor/internal/config"
)

// BuildOptions controls the release build pipeline.
type BuildOptions struct {
	Version   string
	OutputDir string
	CacheDir  string
	Targets   []Target
	SkipTests bool
}

// Builder orchestrates testing, cross-compilation, schema config generation,
// license compliance staging, archiving, and checksum emission.
type Builder struct {
	opts         BuildOptions
	cache        *ArtifactCache
	defaultTOML  []byte
	projectLic   []byte
	easyTierLGPL []byte
	easyTierGPL  []byte
}

func NewBuilder(opts BuildOptions) (*Builder, error) {
	projectLic, err := readVerifiedFile("LICENSE", "")
	if err != nil {
		return nil, err
	}
	lgpl, err := readVerifiedFile(lgplPath, lgplHash)
	if err != nil {
		return nil, err
	}
	gpl, err := readVerifiedFile(gplPath, gplHash)
	if err != nil {
		return nil, err
	}

	return &Builder{
		opts:         opts,
		cache:        NewArtifactCache(opts.CacheDir),
		defaultTOML:  config.RenderDefaultTOML(),
		projectLic:   projectLic,
		easyTierLGPL: lgpl,
		easyTierGPL:  gpl,
	}, nil
}

// Build executes the full release pipeline and returns created bundle paths.
func (b *Builder) Build(ctx context.Context) ([]string, error) {
	if !b.opts.SkipTests {
		if err := b.runTests(ctx); err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(b.opts.OutputDir, 0o755); err != nil {
		return nil, fmt.Errorf("create output dir: %w", err)
	}

	var (
		bundles   []string
		checksums strings.Builder
	)

	for _, t := range b.opts.Targets {
		bundlePath, err := b.buildTarget(ctx, t)
		if err != nil {
			return nil, fmt.Errorf("build %s: %w", t.ID(), err)
		}
		sum, err := fileSHA256(bundlePath)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&checksums, "%s  %s\n", sum, filepath.Base(bundlePath))
		bundles = append(bundles, bundlePath)
		fmt.Printf("built %s (%s)\n", bundlePath, sum[:12])
	}

	checksumFile := filepath.Join(b.opts.OutputDir, "checksums.txt")
	if err := writeFileAtomic(checksumFile, []byte(checksums.String()), 0o644); err != nil {
		return nil, fmt.Errorf("write checksums.txt: %w", err)
	}
	return bundles, nil
}

func (b *Builder) runTests(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "go", "test", "./...")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pre-release tests failed: %w", err)
	}
	return nil
}

func (b *Builder) buildTarget(ctx context.Context, t Target) (string, error) {
	stageDir, err := os.MkdirTemp("", "etm-stage-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	if err := b.compileMonitor(ctx, t, stageDir); err != nil {
		return "", err
	}
	if err := b.stageCore(ctx, t, stageDir); err != nil {
		return "", err
	}
	if err := b.stageConfigAndLicenses(stageDir); err != nil {
		return "", err
	}

	stem := filepath.Join(b.opts.OutputDir, fmt.Sprintf("easytier-monitor_%s_%s", b.opts.Version, t.BundleSlug()))
	return writeBundle(stageDir, stem, t.IsWindows())
}

func (b *Builder) compileMonitor(ctx context.Context, t Target, stageDir string) error {
	outBin := filepath.Join(stageDir, t.ExeName("easytier-monitor"))
	cmd := exec.CommandContext(
		ctx,
		"go", "build",
		"-mod=readonly",
		"-trimpath",
		"-buildvcs=false",
		"-ldflags", "-s -w -X main.version="+b.opts.Version,
		"-o", outBin,
		"./cmd/easytier-monitor",
	)
	cmd.Env = append(os.Environ(),
		"GOOS="+t.OS,
		"GOARCH="+t.Arch,
		"CGO_ENABLED=0",
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (b *Builder) stageCore(ctx context.Context, t Target, stageDir string) error {
	archivePath, err := b.cache.Fetch(ctx, t.CoreArchiveName(), t.CoreDownloadURL(), t.CoreHash)
	if err != nil {
		return err
	}
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open %s: %w", archivePath, err)
	}
	defer zr.Close()

	binDir := filepath.Join(stageDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}

	files := []string{t.ExeName("easytier-core")}
	if t.IsWindows() {
		// easytier-core statically imports Packet.dll on Windows even in no_tun mode.
		files = append(files, "Packet.dll")
	}

	for _, name := range files {
		src := t.CoreArchiveDir() + "/" + name
		data, err := fs.ReadFile(&zr.Reader, src)
		if err != nil {
			return fmt.Errorf("extract %s from %s: %w", src, t.CoreArchiveName(), err)
		}
		if err := os.WriteFile(filepath.Join(binDir, name), data, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (b *Builder) stageConfigAndLicenses(stageDir string) error {
	// Generate default config.toml directly from the authoritative Schema.
	if err := os.WriteFile(filepath.Join(stageDir, "config.toml"), b.defaultTOML, 0o600); err != nil {
		return err
	}
	// Include easytier-monitor's own AGPLv3 license.
	if err := os.WriteFile(filepath.Join(stageDir, "LICENSE"), b.projectLic, 0o644); err != nil {
		return err
	}

	etLicDir := filepath.Join(stageDir, "licenses", "EasyTier")
	if err := os.MkdirAll(etLicDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(etLicDir, "COPYING.LESSER"), b.easyTierLGPL, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(etLicDir, "COPYING"), b.easyTierGPL, 0o644); err != nil {
		return err
	}
	sourceNote := fmt.Sprintf("EasyTier Core %s (unmodified)\n%s\n", coreVersion, coreSrcURL)
	return os.WriteFile(filepath.Join(etLicDir, "SOURCE.txt"), []byte(sourceNote), 0o644)
}
