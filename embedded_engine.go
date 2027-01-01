package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

//go:embed third_party/sleuthkit-4.15.0-win32.zip
var engineArchive []byte

const engineDigest = "c2ebab8105b893d97bd8ce35b88e01985e2a106efc97f03adf95840a631b20ce"

func unpackEngine(caseDir string) (string, error) {
	if fmt.Sprintf("%x", sha256.Sum256(engineArchive)) != engineDigest {
		return "", fmt.Errorf("embedded recovery engine failed checksum verification")
	}
	z, err := zip.NewReader(bytes.NewReader(engineArchive), int64(len(engineArchive)))
	if err != nil {
		return "", err
	}
	// Only unpack onto the already validated destination, never Windows TEMP or the source disk.
	root, err := os.MkdirTemp(caseDir, "engine-")
	if err != nil {
		return "", err
	}
	for _, f := range z.File {
		rel := filepath.FromSlash(f.Name)
		if !filepath.IsLocal(rel) {
			return "", fmt.Errorf("invalid archive path: %q", rel)
		}
		target := filepath.Join(root, rel)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return "", err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return "", fmt.Errorf("unexpected archive entry: %q", rel)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return "", err
		}
		r, err := f.Open()
		if err != nil {
			return "", err
		}
		w, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			r.Close()
			return "", err
		}
		_, copyErr := io.Copy(w, r)
		closeErr := w.Close()
		r.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
	}
	return filepath.Join(root, "sleuthkit-4.15.0-win32", "bin"), nil
}
