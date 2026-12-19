package main

import (
	"fmt"
	"strings"
)

const (
	coreVersion = "v2.7.1"
	coreRepo    = "https://github.com/EasyTier/EasyTier"
	coreSrcURL  = coreRepo + "/archive/refs/tags/" + coreVersion + ".tar.gz"

	lgplPath = "third_party/easytier/COPYING.LESSER"
	lgplHash = "e3a994d82e644b03a792a930f574002658412f62407f5fee083f2555c5f23118"

	gplPath = "third_party/easytier/COPYING"
	gplHash = "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986"
)

// Target describes one cross-compilation platform and its pinned EasyTier Core bundle.
type Target struct {
	OS       string
	Arch     string
	Platform string
	CoreHash string
}

var allTargets = []Target{
	{
		OS:       "linux",
		Arch:     "amd64",
		Platform: "linux-x86_64",
		CoreHash: "8dc4f8576c7a4978c1f000630014b75ec88d172f6cb10935e72092ddd5ec7a9a",
	},
	{
		OS:       "linux",
		Arch:     "arm64",
		Platform: "linux-aarch64",
		CoreHash: "7f4d78aefe7437d7f213089ac7184988665e9c4d1ff163b8ad08637c1c88bb0a",
	},
	{
		OS:       "windows",
		Arch:     "amd64",
		Platform: "windows-x86_64",
		CoreHash: "6279ce18906f345345780b2f0c507125fcae861a54c45cc62efe58d5312de46b",
	},
}

func (t Target) ID() string         { return t.OS + "/" + t.Arch }
func (t Target) BundleSlug() string { return t.OS + "_" + t.Arch }
func (t Target) IsWindows() bool    { return t.OS == "windows" }

func (t Target) ExeName(base string) string {
	if t.IsWindows() {
		return base + ".exe"
	}
	return base
}

func (t Target) CoreArchiveName() string {
	return fmt.Sprintf("easytier-%s-%s.zip", t.Platform, coreVersion)
}

func (t Target) CoreArchiveDir() string {
	return "easytier-" + t.Platform
}

func (t Target) CoreDownloadURL() string {
	return fmt.Sprintf("%s/releases/download/%s/%s", coreRepo, coreVersion, t.CoreArchiveName())
}

// SelectTargets parses "all" or a comma-separated list of os/arch targets.
func SelectTargets(spec string) ([]Target, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "all" {
		return append([]Target(nil), allTargets...), nil
	}

	byID := make(map[string]Target, len(allTargets))
	for _, t := range allTargets {
		byID[t.ID()] = t
	}

	var selected []Target
	seen := make(map[string]bool)
	for _, raw := range strings.Split(spec, ",") {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		t, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown target %q (supported: linux/amd64, linux/arm64, windows/amd64)", id)
		}
		if !seen[id] {
			seen[id] = true
			selected = append(selected, t)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no release targets selected from %q", spec)
	}
	return selected, nil
}
