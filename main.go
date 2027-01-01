// Mok Recovery: a read-only NTFS recovery assistant. No partition repair/write APIs.
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const version = "0.1.1"
const block = 8 * 1024 * 1024

type Disk struct {
	Number            int
	FriendlyName      string
	SerialNumber      string
	UniqueId          string
	Size              int64
	LogicalSectorSize int64
	IsBoot            bool
	IsSystem          bool
	PartitionStyle    string
}

type Source struct {
	Path   string
	Size   int64
	Sector int64
	Disk   *Disk
}
type Candidate struct {
	SignatureByte  int64
	SectorOffset   int64
	Kind           string
	BytesPerSector int64
	VolumeBytes    int64
}

func powershell(script string) ([]byte, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[System.Text.UTF8Encoding]::new(); "+script)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("PowerShell disk query failed: %w", err)
	}
	return out, nil
}

func disks() ([]Disk, error) {
	if runtime.GOOS != "windows" {
		return nil, errors.New("physical disks supported only on Windows")
	}
	b, e := powershell("ConvertTo-Json -Compress -InputObject @(Get-Disk | Select-Object Number,FriendlyName,SerialNumber,UniqueId,Size,LogicalSectorSize,IsBoot,IsSystem,@{Name='PartitionStyle';Expression={[string]$_.PartitionStyle}})")
	if e != nil {
		return nil, e
	}
	var d []Disk
	e = json.Unmarshal(b, &d)
	return d, e
}

func getSource(number int, image string, sector int64) (Source, error) {
	if image != "" {
		if number >= 0 {
			return Source{}, errors.New("choose exactly one source")
		}
		p, e := filepath.Abs(image)
		if e != nil {
			return Source{}, e
		}
		f, e := os.Stat(p)
		if e != nil {
			return Source{}, e
		}
		if !f.Mode().IsRegular() {
			return Source{}, errors.New("image must be a regular file")
		}
		if sector != 512 && sector != 4096 {
			return Source{}, errors.New("image sector must be 512 or 4096")
		}
		if f.Size() < sector || f.Size()%sector != 0 {
			return Source{}, errors.New("image must be a complete sector-aligned raw image")
		}
		return Source{p, f.Size(), sector, nil}, nil
	}
	if number < 0 {
		return Source{}, errors.New("specify --disk N or --image PATH")
	}
	ds, e := disks()
	if e != nil {
		return Source{}, e
	}
	for _, d := range ds {
		if d.Number == number {
			if d.IsBoot || d.IsSystem {
				return Source{}, errors.New("refusing current Windows/boot disk")
			}
			if d.UniqueId == "" && d.SerialNumber == "" {
				return Source{}, errors.New("missing stable source identity")
			}
			if d.Size <= 0 || (d.LogicalSectorSize != 512 && d.LogicalSectorSize != 4096) {
				return Source{}, errors.New("unknown disk geometry")
			}
			return Source{fmt.Sprintf(`\\.\PhysicalDrive%d`, number), d.Size, d.LogicalSectorSize, &d}, nil
		}
	}
	return Source{}, errors.New("disk number not found")
}

func (s Source) confirm() error {
	if s.Disk == nil {
		return nil
	}
	ds, e := disks()
	if e != nil {
		return e
	}
	for _, d := range ds {
		if d.Number == s.Disk.Number && d.UniqueId == s.Disk.UniqueId && d.SerialNumber == s.Disk.SerialNumber && d.Size == s.Size && d.FriendlyName == s.Disk.FriendlyName && !d.IsBoot && !d.IsSystem {
			return nil
		}
	}
	return errors.New("source identity changed; stopped")
}
func (s Source) open() (*os.File, error) {
	if e := s.confirm(); e != nil {
		return nil, e
	}
	return os.Open(s.Path)
}

// Require an existing, ordinary local destination directory on a distinct physical disk.
// Reject UNC, mount points/reparse paths, multi-disk/unknown mapping, and root paths.
func destination(s Source, dir string) (string, error) {
	p, e := filepath.Abs(dir)
	if e != nil {
		return "", e
	}
	st, e := os.Stat(p)
	if e != nil {
		return "", e
	}
	if !st.IsDir() {
		return "", errors.New("destination must be an existing directory")
	}
	if s.Disk != nil {
		root := filepath.VolumeName(p)
		if !regexp.MustCompile(`^[A-Za-z]:$`).MatchString(root) {
			return "", errors.New("use an existing folder on another local physical disk")
		}
		if strings.EqualFold(filepath.Clean(p), root+`\`) {
			return "", errors.New("choose a normal folder, not a drive root")
		}
		q := strings.ReplaceAll(p, "'", "''")
		b, e := powershell("$p=Get-Item -LiteralPath '" + q + "'; while($null -ne $p){if($p.Attributes -band [IO.FileAttributes]::ReparsePoint){throw 'Reparse point'};$p=$p.Parent}; $parts=@(Get-Partition -DriveLetter '" + root[:1] + "'); if($parts.Count -ne 1){throw 'Unknown destination disk'}; $d=Get-Disk -Number $parts[0].DiskNumber; if([string]$d.BusType -in @('Spaces','RAID','Virtual','File Backed Virtual','Unknown')){throw 'Unknown physical destination mapping'}; [int]$d.Number")
		if e != nil {
			return "", e
		}
		n, e := strconv.Atoi(strings.TrimSpace(string(b)))
		if e != nil {
			return "", e
		}
		if n == s.Disk.Number {
			return "", errors.New("DESTINATION IS THE SOURCE HDD; STOPPED")
		}
		if e = s.confirm(); e != nil {
			return "", e
		}
	} else if strings.EqualFold(p, s.Path) {
		return "", errors.New("same source and destination")
	}
	return p, nil
}

func newCase(s Source, dir string) (string, error) {
	p, e := destination(s, dir)
	if e != nil {
		return "", e
	}
	p, e = os.MkdirTemp(p, "mok-recovery-"+time.Now().Format("20060102-150405")+"-")
	if e != nil {
		return "", e
	}
	for _, n := range []string{"dumps", "recovered", "reports"} {
		if e = os.Mkdir(filepath.Join(p, n), 0700); e != nil {
			return "", e
		}
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	e = os.WriteFile(filepath.Join(p, "reports", "source.json"), b, 0600)
	return p, e
}

func checkBoot(b []byte) (int64, int64, bool) {
	if len(b) < 512 || !bytes.Equal(b[3:11], []byte("NTFS    ")) || b[510] != 0x55 || b[511] != 0xaa {
		return 0, 0, false
	}
	bps := int64(binary.LittleEndian.Uint16(b[11:13]))
	if bps != 512 && bps != 4096 {
		return 0, 0, false
	}
	spc := int64(b[13])
	if spc == 0 || spc > 128 || spc&(spc-1) != 0 {
		return 0, 0, false
	}
	n := binary.LittleEndian.Uint64(b[40:48])
	mft := binary.LittleEndian.Uint64(b[48:56])
	mirror := binary.LittleEndian.Uint64(b[56:64])
	if n < 128 || n > uint64((1<<63-1)/bps) || mft == 0 || mirror == 0 || mft >= n/uint64(spc) || mirror >= n/uint64(spc) {
		return 0, 0, false
	}
	return bps, int64(n) * bps, true
}

func scan(s Source, deep bool, log io.Writer) ([]Candidate, error) {
	f, e := s.open()
	if e != nil {
		return nil, e
	}
	defer f.Close()
	edge := int64(128 * 1024 * 1024)
	ranges := [][2]int64{{0, s.Size}}
	if !deep && s.Size > 2*edge {
		ranges = [][2]int64{{0, edge}, {s.Size - edge, s.Size}}
	}
	buf := make([]byte, block)
	var candidates []Candidate
	seen := map[[2]int64]bool{}
	add := func(pos, start, bps, vol int64, kind string) {
		if start < 0 || start%s.Sector != 0 || start > s.Size-vol {
			return
		}
		key := [2]int64{pos, start}
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, Candidate{pos, start / s.Sector, kind, bps, vol})
	}
	var scanned int64
	last := time.Now()
	for _, r := range ranges {
		for off := r[0]; off < r[1]; {
			n := int64(len(buf))
			if n > r[1]-off {
				n = r[1] - off
			}
			nn, err := f.ReadAt(buf[:n], off)
			if err != nil && !(err == io.EOF && int64(nn) == n) {
				return candidates, fmt.Errorf("read error at byte %d: %w; stop using disk if failing", off, err)
			}
			for i := int64(0); i+512 <= int64(nn); i += s.Sector {
				bps, vol, ok := checkBoot(buf[i : i+512])
				if !ok {
					continue
				}
				pos := off + i
				add(pos, pos, bps, vol, "possible primary NTFS boot")
				// NTFS variants may record total sectors excluding the final backup sector.
				add(pos, pos-vol, bps, vol, "possible backup NTFS boot; verify offset")
				add(pos, pos-vol+bps, bps, vol, "possible backup NTFS boot; verify offset")
			}
			off += int64(nn)
			scanned += int64(nn)
			if time.Since(last) > 2*time.Second {
				fmt.Fprintf(log, "Scanned %.2f GiB; %d candidates\n", float64(scanned)/(1<<30), len(candidates))
				last = time.Now()
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].SectorOffset < candidates[j].SectorOffset })
	return candidates, nil
}

func writeReport(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(path, b, 0600)
}

func dump(s Source, caseDir string) error {
	if runtime.GOOS == "windows" {
		root := filepath.VolumeName(caseDir)
		if !regexp.MustCompile(`^[A-Za-z]:$`).MatchString(root) {
			return errors.New("dump requires local NTFS or exFAT destination")
		}
		b, e := powershell("$v=Get-Volume -DriveLetter '" + root[:1] + "'; if($v.FileSystem -notin @('NTFS','exFAT','ReFS')){throw 'Unsupported image destination filesystem'}; [int64]$v.SizeRemaining")
		if e != nil {
			return e
		}
		free, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if e != nil || free < s.Size {
			return errors.New("insufficient space for full disk image")
		}
	}

	f, e := s.open()
	if e != nil {
		return e
	}
	defer f.Close()
	if _, e := os.Stat(filepath.Join(caseDir, "dumps", "disk.img")); !os.IsNotExist(e) {
		return errors.New("completed image already exists")
	}
	path := filepath.Join(caseDir, "dumps", "disk.img.partial")
	o, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	h := sha256.New()
	w := io.MultiWriter(o, h)
	buf := make([]byte, block)
	var done int64
	start := time.Now()
	last := start
	for done < s.Size {
		n := int64(len(buf))
		if n > s.Size-done {
			n = s.Size - done
		}
		nn, err := f.ReadAt(buf[:n], done)
		if err != nil && !(err == io.EOF && int64(nn) == n) {
			o.Close()
			return fmt.Errorf("read error at %d; partial image preserved, do not treat as complete: %w", done, err)
		}
		if int64(nn) != n {
			o.Close()
			return io.ErrUnexpectedEOF
		}
		if _, e = w.Write(buf[:nn]); e != nil {
			o.Close()
			return e
		}
		done += int64(nn)
		if time.Since(last) > 2*time.Second {
			fmt.Printf("Dump %.2f%% | %.1f MiB/s\n", 100*float64(done)/float64(s.Size), float64(done)/(1<<20)/time.Since(start).Seconds())
			last = time.Now()
		}
	}
	if e = o.Sync(); e != nil {
		o.Close()
		return e
	}
	if e = o.Close(); e != nil {
		return e
	}
	final := filepath.Join(caseDir, "dumps", "disk.img")
	if e = os.Rename(path, final); e != nil {
		return e
	}
	return writeReport(filepath.Join(caseDir, "reports", "dump.json"), map[string]any{"bytes": done, "sha256": hex.EncodeToString(h.Sum(nil)), "status": "complete", "note": "hash calculated during read; no second-pass verification"})
}

func engine(dir, name string) (string, error) {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if dir == "" {
		return "", errors.New("specify --engine with the extracted official Sleuth Kit bin folder")
	}
	p, e := filepath.Abs(filepath.Join(dir, name+ext))
	if e != nil {
		return "", e
	}
	st, e := os.Stat(p)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("engine must be an executable regular file")
	}
	return p, nil
}
func tskArgs(s Source, offset int64) []string {
	return []string{"-i", "raw", "-b", strconv.FormatInt(s.Sector, 10), "-o", strconv.FormatInt(offset, 10), s.Path}
}
func outputCommand(path, cmd string, args []string, workingDir string) error {
	out, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer out.Close()
	p := exec.Command(cmd, args...)
	p.Dir = workingDir
	p.Stdout = out
	p.Stderr = os.Stderr
	return p.Run()
}

// A quick structural check, never a claim of byte-perfect recovery.
// Large archives are only checked for an intact central directory; no decompression.
func classify(path string, size int64) string {
	if strings.HasSuffix(path, ".partial") {
		return "failed_or_partial"
	}
	if size == 0 {
		return "empty_unverified"
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".docx", ".xlsx", ".pptx", ".zip", ".hwpx":
		z, e := zip.OpenReader(path)
		if e != nil {
			return "archive_structure_invalid"
		}
		z.Close()
		return "archive_structure_readable_not_integrity_verified"
	case ".pdf", ".png", ".jpg", ".jpeg":
		f, e := os.Open(path)
		if e != nil {
			return "read_error"
		}
		defer f.Close()
		b := make([]byte, 8)
		n, _ := f.Read(b)
		b = b[:n]
		valid := false
		switch ext {
		case ".pdf":
			valid = bytes.HasPrefix(b, []byte("%PDF-"))
		case ".png":
			valid = bytes.HasPrefix(b, []byte{137, 80, 78, 71, 13, 10, 26, 10})
		default:
			valid = bytes.HasPrefix(b, []byte{255, 216, 255})
		}
		if !valid {
			return "signature_mismatch"
		}
		return "signature_matches_not_integrity_verified"
	case ".json":
		if size > 32*1024*1024 {
			return "large_json_unverified"
		}
		b, e := os.ReadFile(path)
		if e != nil || !json.Valid(b) {
			return "json_structure_invalid"
		}
		return "json_structure_readable_not_integrity_verified"
	}
	return "extracted_not_integrity_verified"
}

func inventory(dir, report string) error {
	out, e := os.Create(report)
	if e != nil {
		return e
	}
	defer out.Close()
	cw := csv.NewWriter(out)
	defer cw.Flush()
	_ = cw.Write([]string{"relative_path", "bytes", "category", "status"})
	e = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(dir, p)
		if e != nil {
			return e
		}
		low := strings.ToLower(rel)
		ext := strings.ToLower(filepath.Ext(rel))
		cat := "other"
		if strings.Contains(low, "codex") || strings.Contains(low, ".git"+string(os.PathSeparator)) {
			cat = "codex/project"
		} else {
			switch ext {
			case ".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".java", ".cpp", ".c", ".h", ".cs", ".rs", ".sql", ".json", ".jsonl", ".md", ".toml", ".yaml", ".yml", ".ps1", ".sh", ".ipynb":
				cat = "code/metadata"
			case ".pdf", ".docx", ".xlsx", ".pptx", ".hwp", ".hwpx", ".txt", ".csv":
				cat = "document"
			case ".jpg", ".jpeg", ".png", ".webp", ".mp4", ".mov":
				cat = "media"
			case ".zip", ".7z", ".rar", ".tar", ".gz":
				cat = "archive"
			}
		}
		status := classify(p, info.Size())
		return cw.Write([]string{rel, strconv.FormatInt(info.Size(), 10), cat, status})
	})
	cw.Flush()
	if e != nil {
		return e
	}
	return cw.Error()
}

func recover(s Source, caseDir, eng string, offset int64, mode string) error {
	if offset < 0 || offset >= s.Size/s.Sector {
		return errors.New("offset out of range")
	}
	if e := s.confirm(); e != nil {
		return e
	}
	fs, e := engine(eng, "fsstat")
	if e != nil {
		return e
	}
	rec, e := engine(eng, "tsk_recover")
	if e != nil {
		return e
	}
	args := tskArgs(s, offset)
	reports := filepath.Join(caseDir, "reports")
	recovered := filepath.Join(caseDir, "recovered")
	if e = outputCommand(filepath.Join(reports, "fsstat.txt"), fs, args, caseDir); e != nil {
		return fmt.Errorf("filesystem validation failed, no extraction: %w", e)
	}
	if mode != "all" && mode != "allocated" && mode != "deleted" {
		return errors.New("mode must be all, allocated, or deleted")
	}
	prefix := []string{}
	if mode == "all" {
		prefix = []string{"-e"}
	} else if mode == "allocated" {
		prefix = []string{"-a"}
	}
	if e = s.confirm(); e != nil {
		return e
	}
	p := exec.Command(rec, append(append(prefix, args...), recovered)...)
	p.Dir = caseDir
	p.Stdout = os.Stdout
	p.Stderr = os.Stderr
	runErr := p.Run()
	invErr := inventory(recovered, filepath.Join(reports, "recovered-inventory.csv"))
	if runErr != nil {
		return fmt.Errorf("extraction incomplete; keep partial files, inspect report: %w", runErr)
	}
	return invErr
}

var flsLine = regexp.MustCompile(`^r/r\s+(?:\*\s+)?([0-9]+(?:-[0-9]+){0,2}):\s+(.*)$`)

// Project-first recovery: use filesystem metadata (not file carving), prioritize source and docs,
// preserve path in report, use generated safe output filenames so malicious disk names cannot escape.
func priority(s Source, caseDir, eng string, offset int64) error {
	if offset < 0 || offset >= s.Size/s.Sector {
		return errors.New("offset out of range")
	}
	if e := s.confirm(); e != nil {
		return e
	}
	fs, e := engine(eng, "fsstat")
	if e != nil {
		return e
	}
	fls, e := engine(eng, "fls")
	if e != nil {
		return e
	}
	icat, e := engine(eng, "icat")
	if e != nil {
		return e
	}
	args := tskArgs(s, offset)
	reports := filepath.Join(caseDir, "reports")
	recovered := filepath.Join(caseDir, "recovered")
	if e = outputCommand(filepath.Join(reports, "fsstat.txt"), fs, args, caseDir); e != nil {
		return e
	}
	listing := filepath.Join(reports, "metadata-list.txt")
	if e = outputCommand(listing, fls, append([]string{"-r", "-p"}, args...), caseDir); e != nil {
		return e
	}
	f, e := os.Open(listing)
	if e != nil {
		return e
	}
	defer f.Close()
	csvf, e := os.Create(filepath.Join(reports, "priority-map.csv"))
	if e != nil {
		return e
	}
	defer csvf.Close()
	cw := csv.NewWriter(csvf)
	defer cw.Flush()
	_ = cw.Write([]string{"original_path", "metadata_address", "extracted_name", "status"})
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	seen := map[string]bool{}
	count := 0
	failed := 0
	safeExt := regexp.MustCompile(`^\.[a-z0-9]{1,10}$`)
	allow := regexp.MustCompile(`\.(go|py|js|jsx|ts|tsx|java|cpp|c|h|cs|rs|sql|json|jsonl|md|toml|yaml|yml|ps1|sh|ipynb|pdf|docx|xlsx|pptx|hwp|hwpx|txt|csv|zip)$`)
	for scanner.Scan() {
		m := flsLine.FindStringSubmatch(scanner.Text())
		if m == nil {
			continue
		}
		low := strings.ToLower(strings.ReplaceAll(m[2], `\`, "/"))
		if strings.HasPrefix(low, "node_modules/") || strings.Contains(low, "/node_modules/") || strings.Contains(low, "/windows/") || strings.HasPrefix(low, "windows/") || strings.Contains(low, "/program files/") {
			continue
		}
		// Focus on project paths; other user documents can be recovered with --mode all.
		if !strings.Contains(low, "codex") && !strings.Contains(low, "projects/") && !strings.Contains(low, "github/") && !strings.Contains(low, ".git/") && !strings.Contains(low, ".codex/") {
			continue
		}
		if !allow.MatchString(low) && !strings.Contains(low, "/.git/") {
			continue
		}
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		if count >= 20000 {
			return errors.New("priority extraction limit reached; review partial results")
		}
		ext := filepath.Ext(low)
		if !safeExt.MatchString(ext) {
			ext = ".bin"
		}
		count++
		name := fmt.Sprintf("%06d-%s%s", count, m[1], ext)
		path := filepath.Join(recovered, name)
		// icat output is not a proof of original integrity; deleted/reallocated metadata can be stale.
		err := outputCommand(path, icat, append([]string{"-r"}, append(args, m[1])...), caseDir)
		status := "extracted_not_integrity_verified"
		if err != nil {
			failed++
			status = "failed_or_partial"
			_ = os.Rename(path, path+".partial")
			name += ".partial"
		}
		_ = cw.Write([]string{m[2], m[1], name, status})
		if count%100 == 0 {
			fmt.Printf("Priority files: %d (%d errors)\n", count, failed)
			cw.Flush()
		}
	}
	if e = scanner.Err(); e != nil {
		return e
	}
	cw.Flush()
	if e = cw.Error(); e != nil {
		return e
	}
	if e = inventory(recovered, filepath.Join(reports, "recovered-inventory.csv")); e != nil {
		return e
	}
	fmt.Printf("Priority extraction: %d files, %d failed; inspect priority-map.csv.\n", count, failed)
	return nil
}

func wizard() error {
	input := bufio.NewReader(os.Stdin)
	ask := func(label string) (string, error) {
		fmt.Print(label)
		value, e := input.ReadString('\n')
		if e != nil {
			return "", e
		}
		return strings.TrimSpace(value), nil
	}
	fmt.Println("Mok Recovery " + version + " | Read-only recovery wizard")
	fmt.Println("DO NOT initialize or format the lost disk. Run from a separate healthy SSD.")
	if e := run([]string{"list"}); e != nil {
		return e
	}
	disk, e := ask("Lost HDD disk number (verify model and size): ")
	if e != nil {
		return e
	}
	n, e := strconv.Atoi(disk)
	if e != nil {
		return errors.New("invalid disk number")
	}
	src, e := getSource(n, "", 512)
	if e != nil {
		return e
	}
	fmt.Printf("Selected READ-ONLY source: #%d %s %.2f GiB\n", n, src.Disk.FriendlyName, float64(src.Size)/(1<<30))
	again, e := ask("Retype the source number to confirm: ")
	if e != nil || again != disk {
		return errors.New("selection cancelled")
	}
	dest, e := ask("Existing OUTPUT folder on a DIFFERENT physical disk (e.g. C:\\Recovery): ")
	if e != nil {
		return e
	}
	dest = strings.Trim(dest, `"`)
	if _, e = destination(src, dest); e != nil {
		return e
	}
	for {
		fmt.Println("\n1 Quick scan (first/last 128 MiB)\n2 Deep scan (whole disk)\n3 Project/Codex priority recovery\n4 Extract all available files\n5 Full disk image + SHA-256\n0 Exit")
		choice, e := ask("Select: ")
		if e != nil {
			return e
		}
		if choice == "0" {
			return nil
		}
		commands := map[string]string{"1": "quick", "2": "deep", "3": "priority", "4": "recover", "5": "dump"}
		cmd, ok := commands[choice]
		if !ok {
			fmt.Println("Invalid choice")
			continue
		}
		args := []string{cmd, "--disk", disk, "--confirm", again, "--dest", dest}
		if choice == "3" || choice == "4" {
			off, e := ask("Candidate sector offset from scan (verify correct filesystem): ")
			if e != nil {
				return e
			}
			args = append(args, "--offset", off)
		}
		if e := run(args); e != nil {
			fmt.Println("STOP:", e)
		}
		_, e = ask("Press Enter to continue: ")
		if e != nil {
			return e
		}
	}
}

func main() {
	if len(os.Args) == 1 && runtime.GOOS == "windows" {
		if e := wizard(); e != nil {
			fmt.Fprintln(os.Stderr, "STOP:", e)
			fmt.Println("Press Enter to close.")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		return
	}
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, "STOP:", e)
		os.Exit(1)
	}
}
func run(argv []string) error {
	if len(argv) == 0 || argv[0] == "help" {
		fmt.Println("Mok Recovery " + version + "\nCommands: list | quick | deep | dump | priority | recover\n--disk N OR --image FILE, --dest existing-folder\npriority/recover: --offset SECTOR [--engine optional-TSK-bin-folder] [--mode all|allocated|deleted]\nPhysical disk commands require administrator. No original-disk writes.")
		return nil
	}
	cmd := argv[0]
	if cmd == "list" {
		ds, e := disks()
		if e != nil {
			return e
		}
		for _, d := range ds {
			fmt.Printf("%d | %s | %.2f GiB | sector %d | boot:%t system:%t | partition-style:%s\n", d.Number, d.FriendlyName, float64(d.Size)/(1<<30), d.LogicalSectorSize, d.IsBoot, d.IsSystem, d.PartitionStyle)
		}
		return nil
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	num := fs.Int("disk", -1, "physical disk number")
	image := fs.String("image", "", "raw image")
	sector := fs.Int64("sector", 512, "raw image logical sector")
	dest := fs.String("dest", "", "existing output folder on another disk")
	eng := fs.String("engine", "", "optional external TSK bin folder (default embedded on Windows)")
	offset := fs.Int64("offset", -1, "verified candidate sector offset")
	mode := fs.String("mode", "all", "all/allocated/deleted")
	confirm := fs.String("confirm", "", "physical source disk number printed by list")
	if e := fs.Parse(argv[1:]); e != nil {
		return e
	}
	switch cmd {
	case "quick", "deep", "dump", "priority", "recover":
	default:
		return errors.New("unknown command")
	}
	s, e := getSource(*num, *image, *sector)
	if e != nil {
		return e
	}
	if s.Disk != nil && *confirm != strconv.Itoa(s.Disk.Number) {
		return errors.New("use --confirm with same physical disk number after verifying model and size")
	}
	if s.Disk != nil {
		fmt.Printf("READ ONLY: disk %d %s %.2f GiB\n", s.Disk.Number, s.Disk.FriendlyName, float64(s.Size)/(1<<30))
	}
	if *dest == "" {
		return errors.New("specify destination folder")
	}
	caseDir, e := newCase(s, *dest)
	if e != nil {
		return e
	}
	fmt.Println("Case:", caseDir)
	if (cmd == "priority" || cmd == "recover") && *eng == "" {
		if runtime.GOOS != "windows" {
			return errors.New("specify --engine for non-Windows extraction")
		}
		if *offset < 0 || *offset >= s.Size/s.Sector {
			return errors.New("offset out of range")
		}
		*eng, e = unpackEngine(caseDir)
		if e != nil {
			return e
		}
	}
	switch cmd {
	case "quick", "deep":
		c, err := scan(s, cmd == "deep", os.Stdout)
		if e = writeReport(filepath.Join(caseDir, "reports", "ntfs-candidates.json"), c); e != nil {
			return e
		}
		for _, d := range c {
			fmt.Printf("Offset=%d | %s | %.2f GiB\n", d.SectorOffset, d.Kind, float64(d.VolumeBytes)/(1<<30))
		}
		fmt.Println("Candidates are hypotheses, verify with fsstat; scan does not recover files.")
		return err
	case "dump":
		return dump(s, caseDir)
	case "priority":
		return priority(s, caseDir, *eng, *offset)
	case "recover":
		return recover(s, caseDir, *eng, *offset, *mode)
	}
	return nil
}
