package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func boot(sector int64, n uint64) []byte {
	b := make([]byte, sector)
	copy(b[3:11], []byte("NTFS    "))
	binary.LittleEndian.PutUint16(b[11:13], uint16(sector))
	b[13] = 8
	binary.LittleEndian.PutUint64(b[40:48], n)
	binary.LittleEndian.PutUint64(b[48:56], 4)
	binary.LittleEndian.PutUint64(b[56:64], 8)
	b[510] = 0x55
	b[511] = 0xaa
	return b
}
func fixture(t *testing.T) (Source, string, [32]byte) {
	t.Helper()
	dir := t.TempDir()
	b := make([]byte, 4*1024*1024)
	copy(b[1024*1024:], boot(512, 2048))
	copy(b[2*1024*1024-512:], boot(512, 2048))
	path := filepath.Join(dir, "synthetic.img")
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	s, e := getSource(-1, path, 512)
	if e != nil {
		t.Fatal(e)
	}
	return s, dir, sha256.Sum256(b)
}
func TestBootAndScan(t *testing.T) {
	s, _, before := fixture(t)
	c, e := scan(s, false, &bytes.Buffer{})
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, x := range c {
		if x.SectorOffset == 2048 && x.Kind == "possible primary NTFS boot" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing primary: %+v", c)
	}
	b, _ := os.ReadFile(s.Path)
	if sha256.Sum256(b) != before {
		t.Fatal("source modified")
	}
	if _, _, ok := checkBoot(make([]byte, 512)); ok {
		t.Fatal("invalid boot accepted")
	}
}
func TestDump(t *testing.T) {
	s, dir, before := fixture(t)
	c, e := newCase(s, dir)
	if e != nil {
		t.Fatal(e)
	}
	if e = dump(s, c); e != nil {
		t.Fatal(e)
	}
	got, e := os.ReadFile(filepath.Join(c, "dumps", "disk.img"))
	if e != nil || sha256.Sum256(got) != before {
		t.Fatal("image differs")
	}
	src, _ := os.ReadFile(s.Path)
	if sha256.Sum256(src) != before {
		t.Fatal("source modified")
	}
	if e = dump(s, c); e == nil {
		t.Fatal("completed image may be overwritten")
	}
}
func TestInvalidInput(t *testing.T) {
	s, dir, _ := fixture(t)
	if _, e := getSource(0, s.Path, 512); e == nil {
		t.Fatal("accepted two sources")
	}
	if _, e := destination(s, filepath.Join(dir, "missing")); e == nil {
		t.Fatal("accepted missing destination")
	}
	if _, e := getSource(-1, s.Path, 2048); e == nil {
		t.Fatal("accepted invalid sector")
	}
	if e := run([]string{"bogus", "--image", s.Path}); e == nil {
		t.Fatal("unknown command accepted")
	}
}
func TestClassification(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "data.json")
	_ = os.WriteFile(f, []byte(`{"ok":true}`), 0600)
	if got := classify(f, 11); got != "json_structure_readable_not_integrity_verified" {
		t.Fatal(got)
	}
	_ = os.WriteFile(f, []byte("bad"), 0600)
	if got := classify(f, 3); got != "json_structure_invalid" {
		t.Fatal(got)
	}
	if got := classify(f+".partial", 3); got != "failed_or_partial" {
		t.Fatal(got)
	}
}
func TestPriorityPipeline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux mock engine")
	}
	s, d, before := fixture(t)
	eng := filepath.Join(d, "eng")
	_ = os.Mkdir(eng, 0700)
	scripts := map[string]string{"fsstat": "#!/bin/sh\necho NTFS\n", "fls": "#!/bin/sh\nprintf 'r/r 42-128-1: Documents/Codex/project/main.py\\nr/r 43-128-1: Documents/Codex/project/node_modules/skip.js\\n'\n", "icat": "#!/bin/sh\nprintf 'print(123)\\n'\n"}
	for n, b := range scripts {
		if e := os.WriteFile(filepath.Join(eng, n), []byte(b), 0700); e != nil {
			t.Fatal(e)
		}
	}
	c, e := newCase(s, d)
	if e != nil {
		t.Fatal(e)
	}
	if e = priority(s, c, eng, 2048); e != nil {
		t.Fatal(e)
	}
	files, e := os.ReadDir(filepath.Join(c, "recovered"))
	if e != nil || len(files) != 1 {
		t.Fatalf("unexpected files %v %v", files, e)
	}
	report, e := os.ReadFile(filepath.Join(c, "reports", "priority-map.csv"))
	if e != nil || !strings.Contains(string(report), "Documents/Codex/project/main.py") {
		t.Fatal("metadata mapping missing")
	}
	b, _ := os.ReadFile(s.Path)
	if sha256.Sum256(b) != before {
		t.Fatal("source modified")
	}
}
func TestReport(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "r.json")
	if e := writeReport(p, []Candidate{{SectorOffset: 2048}}); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(p)
	var c []Candidate
	if e := json.Unmarshal(b, &c); e != nil || len(c) != 1 {
		t.Fatal("invalid report")
	}
}
