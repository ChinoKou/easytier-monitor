// Command release builds portable distribution bundles containing the compiled
// easytier-monitor binary, pinned EasyTier Core, schema-generated default
// config.toml, and required license notices.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"regexp"
	"syscall"
)

var validVersion = regexp.MustCompile(`^(dev|v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?)$`)

func main() {
	log.SetFlags(0)

	var (
		version    = flag.String("version", "dev", "release version (dev or vMAJOR.MINOR.PATCH[-suffix])")
		targetSpec = flag.String("targets", "all", "target list: all or comma-separated os/arch (e.g. linux/amd64,windows/amd64)")
		outDir     = flag.String("out", "dist", "output directory for release archives and checksums.txt")
		cacheDir   = flag.String("cache", ".cache/release", "download cache directory for EasyTier Core bundles")
		skipTests  = flag.Bool("skip-tests", false, "skip running go test ./... before building")
	)
	flag.Parse()

	if flag.NArg() != 0 || !validVersion.MatchString(*version) {
		flag.Usage()
		os.Exit(2)
	}

	targets, err := SelectTargets(*targetSpec)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	builder, err := NewBuilder(BuildOptions{
		Version:   *version,
		OutputDir: *outDir,
		CacheDir:  *cacheDir,
		Targets:   targets,
		SkipTests: *skipTests,
	})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := builder.Build(ctx); err != nil {
		log.Fatal(err)
	}
}
