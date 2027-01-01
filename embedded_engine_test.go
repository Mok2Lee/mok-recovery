package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEmbeddedEngine(t *testing.T) {
	bin, err := unpackEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"fsstat.exe", "fls.exe", "icat.exe", "tsk_recover.exe"} {
		b, err := os.ReadFile(filepath.Join(bin, file))
		if err != nil || len(b) < 2 || string(b[:2]) != "MZ" {
			t.Fatalf("missing or wrong executable %s: %v", file, err)
		}
	}
}
