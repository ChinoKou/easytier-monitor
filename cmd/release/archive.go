package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Fixed timestamp keeps release archives reproducible across builds.
var reproducibleMtime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func writeBundle(stageDir, stem string, asZip bool) (string, error) {
	dst := stem + ".tar.gz"
	if asZip {
		dst = stem + ".zip"
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".bundle-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	err = writeArchive(tmp, stageDir, asZip)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func writeArchive(out io.Writer, stageDir string, asZip bool) (err error) {
	var (
		zw *zip.Writer
		tw *tar.Writer
	)
	if asZip {
		zw = zip.NewWriter(out)
		defer func() { err = errors.Join(err, zw.Close()) }()
	} else {
		gz, gzErr := gzip.NewWriterLevel(out, gzip.BestCompression)
		if gzErr != nil {
			return gzErr
		}
		tw = tar.NewWriter(gz)
		defer func() { err = errors.Join(err, tw.Close(), gz.Close()) }()
	}

	root := os.DirFS(stageDir)
	return fs.WalkDir(root, ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		data, err := fs.ReadFile(root, rel)
		if err != nil {
			return err
		}

		archivePath := "easytier-monitor/" + rel
		mode := fileModeForBundle(rel)

		if asZip {
			hdr := &zip.FileHeader{
				Name:     archivePath,
				Method:   zip.Deflate,
				Modified: reproducibleMtime,
			}
			hdr.SetMode(mode)
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			_, err = w.Write(data)
			return err
		}

		hdr := &tar.Header{
			Name:    archivePath,
			Mode:    int64(mode.Perm()),
			Size:    int64(len(data)),
			ModTime: reproducibleMtime,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
}

func fileModeForBundle(rel string) fs.FileMode {
	switch rel {
	case "easytier-monitor", "bin/easytier-core":
		return 0o755
	case "config.toml":
		return 0o600
	default:
		return 0o644
	}
}
