package seccheck

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Status is the outcome of a single security or eMMC check item.
type Status string

const (
	Pass Status = "PASS"
	Fail Status = "FAIL"
	Skip Status = "SKIP"
)

// maxConfigDecompress bounds /proc/config.gz decompression so a corrupt file never exhausts RAM.
const maxConfigDecompress = 8 << 20

// maxNodeScanEntriesPerRoot bounds each procfs/sysfs root walk independently so a large /sys/module
// tree can never starve /proc/driver, /proc/net, or /proc/idme, and hitting the cap fails rather
// than silently passing.
const maxNodeScanEntriesPerRoot = 16384

// Item is one named verification claim and its live result.
type Item struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Status   Status `json:"status"`
	Detail   string `json:"detail"`
}

// Report is the complete read-only security and eMMC self-check result.
type Report struct {
	Board         string `json:"board"`
	KernelRelease string `json:"kernel_release"`
	ConfigSHA256  string `json:"config_sha256,omitempty"`
	BaselinePath  string `json:"baseline_path,omitempty"`
	Overall       Status `json:"overall"`
	PassedCount   int    `json:"passed"`
	FailedCount   int    `json:"failed"`
	SkippedCount  int    `json:"skipped"`
	Items         []Item `json:"items"`
}

// Passed reports whether zero items failed.
func (r Report) Passed() bool { return r.FailedCount == 0 }

// FailedIDs returns the IDs of all failing check items in check order.
func (r Report) FailedIDs() []string {
	var ids []string
	for _, it := range r.Items {
		if it.Status == Fail {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

// SensorState returns a concise state string (always <= 250 bytes) for Home Assistant's
// diagnostic text sensor: "pass", or "fail: <check_ids>".
func (r Report) SensorState() string {
	if r.Passed() {
		return "pass"
	}
	s := "fail: " + strings.Join(r.FailedIDs(), ", ")
	if len(s) > 250 {
		s = s[:247] + "..."
	}
	return s
}

// FormatText renders the report as deterministic plain text for CLI output and diagnostics bundles.
func (r Report) FormatText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "board: %s\n", r.Board)
	if r.KernelRelease != "" {
		fmt.Fprintf(&b, "kernel: %s\n", r.KernelRelease)
	}
	if r.ConfigSHA256 != "" {
		fmt.Fprintf(&b, "config_sha256: %s\n", r.ConfigSHA256)
	}
	if r.BaselinePath != "" {
		fmt.Fprintf(&b, "baseline: %s\n", r.BaselinePath)
	}
	fmt.Fprintf(&b, "overall: %s (%d passed, %d skipped, %d failed)\n",
		r.Overall, r.PassedCount, r.SkippedCount, r.FailedCount)
	for _, it := range r.Items {
		fmt.Fprintf(&b, "%-4s %-24s [%s] %s\n", it.Status, it.ID, it.Category, it.Detail)
	}
	return b.String()
}

type cachedDevMemProbe struct {
	addr int64
	err  error
}

type cachedConfigGz struct {
	modNano int64
	size    int64
	data    []byte
}

// BootCache memoizes boot-invariant kernel probes (specifically the /dev/mem STRICT_DEVMEM read,
// which logs a rate-limited kernel message on every attempt, and /proc/config.gz decompression)
// so periodic background diagnostics check them once per boot rather than 144 times a day.
type BootCache struct {
	mu     sync.Mutex
	devMem map[string]cachedDevMemProbe
	cfgGz  map[string]cachedConfigGz
}

func (c *BootCache) probeDevMemOnce(devMemPath string, addr int64, fn func(string, int64) error) error {
	if c == nil {
		return fn(devMemPath, addr)
	}
	c.mu.Lock()
	if c.devMem != nil {
		if got, ok := c.devMem[devMemPath]; ok && got.addr == addr {
			c.mu.Unlock()
			return got.err
		}
	}
	c.mu.Unlock()

	err := fn(devMemPath, addr)

	c.mu.Lock()
	if c.devMem == nil {
		c.devMem = map[string]cachedDevMemProbe{}
	}
	c.devMem[devMemPath] = cachedDevMemProbe{addr: addr, err: err}
	c.mu.Unlock()
	return err
}

func (c *BootCache) readConfigGzOnce(path string) ([]byte, error) {
	if c == nil {
		return readProcConfigGz(path)
	}
	fi, statErr := os.Stat(path)
	if statErr != nil {
		return nil, statErr
	}
	modNano := fi.ModTime().UnixNano()
	size := fi.Size()

	c.mu.Lock()
	if c.cfgGz != nil {
		if got, ok := c.cfgGz[path]; ok && got.modNano == modNano && got.size == size {
			c.mu.Unlock()
			return got.data, nil
		}
	}
	c.mu.Unlock()

	b, err := readProcConfigGz(path)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if c.cfgGz == nil {
		c.cfgGz = map[string]cachedConfigGz{}
	}
	c.cfgGz[path] = cachedConfigGz{modNano: modNano, size: size, data: b}
	c.mu.Unlock()
	return b, nil
}

// Env configures where Run reads live kernel and system state. A zero Env reads the live system
// rooted at "/". Tests supply a temporary Root directory and stub probes.
type Env struct {
	Root                 string
	Board                string
	WifiIface            string
	OnAndroid            bool
	SSHEnabled           bool
	AirPlay2Active       bool
	BaselinePath         string
	ExpectedConfigSHA256 string
	SettleGate           bool
	RequireMainline      bool
	RequireWPA3          bool
	Cache                *BootCache

	// Optional overrides for unit tests; nil uses the standard read-only live probes.
	ProbeDevMem func(devMemPath string, physAddr int64) error
	QueryWPACLI func(ctx context.Context) (string, error)
}

func (e Env) root() string {
	if e.Root == "" {
		return "/"
	}
	return e.Root
}

func (e Env) path(rel string) string {
	return filepath.Join(e.root(), strings.TrimPrefix(rel, "/"))
}

func (e Env) board() string {
	if e.Board != "" {
		return e.Board
	}
	if layout.Board != "" {
		return layout.Board
	}
	return "unknown"
}

func (e Env) wifiIface() string {
	if e.WifiIface != "" {
		return e.WifiIface
	}
	return layout.WifiInterface()
}

// IsDefaultRoot reports whether Env points at the live root filesystem "/".
func (e Env) IsDefaultRoot() bool {
	return e.Root == "" || filepath.Clean(e.Root) == "/"
}

// Run performs all read-only kernel security and eMMC-protection checks.
func Run(ctx context.Context, env Env) Report {
	if ctx == nil {
		ctx = context.Background()
	}
	if env.SettleGate {
		env.RequireMainline = true
	}
	rep := Report{
		Board:         env.board(),
		KernelRelease: readTrim(env.path("proc/sys/kernel/osrelease")),
	}
	isMainline := isMainlineKernel(rep.KernelRelease) || env.RequireMainline

	add := func(id, cat string, st Status, detail string) {
		rep.Items = append(rep.Items, Item{
			ID:       id,
			Category: cat,
			Status:   st,
			Detail:   detail,
		})
		switch st {
		case Pass:
			rep.PassedCount++
		case Fail:
			rep.FailedCount++
		default:
			rep.SkippedCount++
		}
	}

	cfg, hasCfg, hasBaseline := checkKernelConfig(env, isMainline, &rep, add)
	strictMainline := isMainline || hasBaseline

	checkKernelCmdline(env, add)
	checkKernelSysctls(env, strictMainline, add)
	checkFSSysctls(env, add)
	checkDevMem(env, cfg, hasCfg, strictMainline, add)
	checkRootAndTmpfsMounts(env, add)
	checkUserdataEmmcMounts(env, strictMainline, add)
	checkSwapAndPstore(env, add)
	checkEmmcStat(env, isMainline, hasBaseline, add)
	checkWorldWritableNodes(ctx, env, strictMainline, add)
	checkOpenPorts(env, add)
	checkWifiSecurity(ctx, env, add)

	if rep.FailedCount > 0 {
		rep.Overall = Fail
	} else {
		rep.Overall = Pass
	}
	return rep
}

// Strict reports whether the check holds this device to its rules: a mainline (6.x) kernel, or a
// board that ships a hardening baseline. On the vendor kernels the rules were not written for (the
// Shows' 4.9, the Dots' 4.x and 5.4), a writable root, UBIFS userdata or an add-on's listener is how
// the device is built, not a regression, so a verdict there would read as a failure nobody can fix.
func Strict(env Env) bool {
	return isMainlineKernel(readTrim(env.path("proc/sys/kernel/osrelease"))) || HasBaseline(env)
}

func isMainlineKernel(rel string) bool {
	majorStr, _, _ := strings.Cut(strings.TrimSpace(rel), ".")
	major, err := strconv.Atoi(majorStr)
	return err == nil && major >= 6
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// HasBaseline reports whether a hardening baseline ships for this board (baseline-<board>.json or
// baseline.json): what turns boot.sh's settle gate on.
func HasBaseline(env Env) bool {
	p := resolveBaselinePath(env)
	if p == "" {
		return false
	}
	fi, err := os.Stat(p) // an explicit --baseline may name a file that is not there
	return err == nil && fi.Mode().IsRegular()
}

func resolveBaselinePath(env Env) string {
	if env.BaselinePath != "" {
		return env.BaselinePath
	}
	candidates := []string{
		env.path("usr/share/techo5/security/baseline-" + env.board() + ".json"),
		env.path("usr/share/techo5/security/baseline.json"),
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func resolveExpectedConfigHash(env Env) (string, error) {
	raw := strings.TrimSpace(env.ExpectedConfigSHA256)
	if raw != "" {
		if isHexSHA256(raw) {
			return strings.ToLower(raw), nil
		}
		b, err := os.ReadFile(raw)
		if err != nil {
			return "", fmt.Errorf("reading expected config hash %s: %w", raw, err)
		}
		fields := strings.Fields(string(b))
		if len(fields) == 0 || !isHexSHA256(fields[0]) {
			return "", fmt.Errorf("invalid sha256 in %s", raw)
		}
		return strings.ToLower(fields[0]), nil
	}
	candidates := []string{
		env.path("usr/share/techo5/security/kernel-config-" + env.board() + ".sha256"),
		env.path("usr/share/techo5/security/kernel-config.sha256"),
		env.path("usr/share/techo5/kernel/kernel.config.sha256"),
	}
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		fields := strings.Fields(string(b))
		if len(fields) > 0 && isHexSHA256(fields[0]) {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", nil
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func readProcConfigGz(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	b, err := io.ReadAll(io.LimitReader(gz, maxConfigDecompress+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxConfigDecompress {
		return nil, errors.New("/proc/config.gz exceeds 8 MiB limit")
	}
	return b, nil
}

func checkKernelConfig(env Env, isMainline bool, rep *Report, add func(string, string, Status, string)) (map[string]string, bool, bool) {
	blPath := resolveBaselinePath(env)
	wantHash, hashErr := resolveExpectedConfigHash(env)
	if hashErr != nil {
		add("kernel_config_hash", "security", Fail, hashErr.Error())
	}

	if env.SettleGate && !isMainlineKernel(rep.KernelRelease) {
		add("kernel_config", "security", Fail,
			fmt.Sprintf("settle gate requires a mainline >= 6.x kernel, got %q", rep.KernelRelease))
		return nil, false, true
	}

	requireConfig := blPath != "" || wantHash != "" || env.RequireMainline || env.SettleGate
	cfgBytes, err := env.Cache.readConfigGzOnce(env.path("proc/config.gz"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !requireConfig {
			add("kernel_config", "security", Skip, "no /proc/config.gz or shipped baseline on this kernel")
			return nil, false, false
		}
		add("kernel_config", "security", Fail, fmt.Sprintf("reading /proc/config.gz: %v", err))
		return nil, false, blPath != "" || env.SettleGate
	}

	sum := sha256.Sum256(cfgBytes)
	rep.ConfigSHA256 = hex.EncodeToString(sum[:])

	if hashErr == nil {
		if wantHash != "" {
			if rep.ConfigSHA256 != wantHash {
				add("kernel_config_hash", "security", Fail,
					fmt.Sprintf("running config sha256 %s != release %s", rep.ConfigSHA256, wantHash))
			} else {
				add("kernel_config_hash", "security", Pass, "matches release sha256 "+wantHash[:12])
			}
		} else {
			add("kernel_config_hash", "security", Pass, "running /proc/config.gz sha256 "+rep.ConfigSHA256[:12])
		}
	}

	cfg := ParseKernelConfig(string(cfgBytes))

	if env.SettleGate && blPath == "" {
		add("kernel_config", "security", Fail,
			"settle gate requires a shipped board baseline JSON (/usr/share/techo5/security/baseline-<board>.json)")
		return cfg, true, true
	}

	var bl Baseline
	hasBaseline := false
	if blPath != "" {
		rep.BaselinePath = blPath
		loaded, loadErr := LoadBaseline(blPath)
		if loadErr != nil {
			add("kernel_config", "security", Fail, fmt.Sprintf("loading baseline %s: %v", blPath, loadErr))
			return cfg, true, true
		}
		bl = loaded
		hasBaseline = true
	} else if env.RequireMainline {
		bl = defaultMainlineBaselineForBoard(env.board())
		hasBaseline = true
	}

	if !hasBaseline {
		if isMainline && cfg["CONFIG_IKCONFIG_PROC"] != "y" {
			add("kernel_config", "security", Fail, "CONFIG_IKCONFIG_PROC is not y")
			return cfg, true, false
		}
		add("kernel_config", "security", Pass,
			fmt.Sprintf("/proc/config.gz readable (%d symbols, no board baseline file)", len(cfg)))
		return cfg, true, false
	}

	fails := CheckConfigAgainstBaseline(cfg, bl)
	if len(fails) > 0 {
		shown := fails
		if len(shown) > 6 {
			shown = append(append([]string(nil), shown[:6]...), fmt.Sprintf("+%d more", len(fails)-6))
		}
		add("kernel_config", "security", Fail, "baseline regressions: "+strings.Join(shown, "; "))
		return cfg, true, true
	}
	add("kernel_config", "security", Pass,
		fmt.Sprintf("matches baseline %s (%d enabled, %d disabled, %d waivers)",
			bl.Board, len(bl.RequiredEnabled), len(bl.RequiredDisabled), len(bl.DocumentedExceptions)))
	return cfg, true, true
}

func checkKernelCmdline(env Env, add func(string, string, Status, string)) {
	for _, marker := range []string{"etc/techo5-bench", "init.bench", "run/techo5/bench"} {
		if _, err := os.Lstat(env.path(marker)); err == nil {
			add("kernel_cmdline", "security", Fail, "bench marker present in image: /"+marker)
			return
		}
	}
	b, err := os.ReadFile(env.path("proc/cmdline"))
	if err != nil {
		add("kernel_cmdline", "security", Fail, fmt.Sprintf("reading /proc/cmdline: %v", err))
		return
	}
	var bad []string
	for _, tok := range strings.Fields(string(b)) {
		switch {
		case tok == "nokaslr",
			tok == "rodata=off", tok == "rodata=0",
			tok == "init_on_alloc=0",
			tok == "init_on_free=0",
			tok == "page_table_check=off",
			tok == "mitigations=off",
			tok == "kpti=off", tok == "kpti=0",
			tok == "sysrq_always_enabled",
			tok == "kgdbwait",
			tok == "bench=1",
			strings.HasPrefix(tok, "kgdboc="),
			strings.HasPrefix(tok, "techo5.bench="),
			strings.HasPrefix(tok, "user_debug="),
			tok == "init=/init-bench", strings.HasPrefix(tok, "init=/bench"),
			tok == "rdinit=/init-bench", strings.HasPrefix(tok, "rdinit=/bench"):
			bad = append(bad, tok)
		}
	}
	if len(bad) > 0 {
		add("kernel_cmdline", "security", Fail, "forbidden boot parameters: "+strings.Join(bad, ", "))
		return
	}
	add("kernel_cmdline", "security", Pass, "no debug, bench, or mitigation-off boot parameters")
}

func readSysctlInt(path string) (int, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, true, err
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, true, err
	}
	return v, true, nil
}

func checkKernelSysctls(env Env, strictKptr bool, add func(string, string, Status, string)) {
	var fails []string
	var okParts []string

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/dmesg_restrict")); err != nil {
		fails = append(fails, "dmesg_restrict: "+err.Error())
	} else if !present || v != 1 {
		fails = append(fails, fmt.Sprintf("dmesg_restrict=%d (want 1)", v))
	} else {
		okParts = append(okParts, "dmesg_restrict=1")
	}

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/kptr_restrict")); err != nil {
		fails = append(fails, "kptr_restrict: "+err.Error())
	} else if present {
		if v < 1 {
			fails = append(fails, fmt.Sprintf("kptr_restrict=%d (want >=1)", v))
		} else {
			okParts = append(okParts, fmt.Sprintf("kptr_restrict=%d", v))
		}
	} else if strictKptr {
		fails = append(fails, "kptr_restrict missing")
	}

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/unprivileged_bpf_disabled")); err != nil {
		fails = append(fails, "unprivileged_bpf_disabled: "+err.Error())
	} else if present {
		if v < 1 {
			fails = append(fails, fmt.Sprintf("unprivileged_bpf_disabled=%d (want >=1)", v))
		} else {
			okParts = append(okParts, fmt.Sprintf("unprivileged_bpf_disabled=%d", v))
		}
	} else {
		okParts = append(okParts, "bpf_syscall=absent")
	}

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/sysrq")); err != nil {
		fails = append(fails, "sysrq: "+err.Error())
	} else if present && v != 0 {
		fails = append(fails, fmt.Sprintf("sysrq=%d (want 0)", v))
	}

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/ctrl-alt-del")); err != nil {
		fails = append(fails, "ctrl-alt-del: "+err.Error())
	} else if present && v != 0 {
		fails = append(fails, fmt.Sprintf("ctrl-alt-del=%d (want 0)", v))
	}

	if v, present, err := readSysctlInt(env.path("proc/sys/kernel/yama/ptrace_scope")); err != nil {
		fails = append(fails, "yama.ptrace_scope: "+err.Error())
	} else if present {
		if v < 1 {
			fails = append(fails, fmt.Sprintf("yama.ptrace_scope=%d (want >=1)", v))
		} else {
			okParts = append(okParts, fmt.Sprintf("ptrace_scope=%d", v))
		}
	}

	if len(fails) > 0 {
		add("sysctl_kernel", "security", Fail, strings.Join(fails, "; "))
		return
	}
	add("sysctl_kernel", "security", Pass, strings.Join(okParts, ", "))
}

func checkFSSysctls(env Env, add func(string, string, Status, string)) {
	var fails []string
	var okParts []string

	for _, req := range []struct {
		name     string
		minValue int
		required bool
	}{
		{"protected_symlinks", 1, true},
		{"protected_hardlinks", 1, true},
		{"protected_fifos", 1, false},
		{"protected_regular", 1, false},
	} {
		v, present, err := readSysctlInt(env.path("proc/sys/fs/" + req.name))
		if err != nil {
			fails = append(fails, req.name+": "+err.Error())
			continue
		}
		if !present {
			if req.required {
				fails = append(fails, req.name+" missing")
			}
			continue
		}
		if v < req.minValue {
			fails = append(fails, fmt.Sprintf("%s=%d (want >=%d)", req.name, v, req.minValue))
		} else {
			okParts = append(okParts, fmt.Sprintf("%s=%d", req.name, v))
		}
	}

	if len(fails) > 0 {
		add("sysctl_fs", "security", Fail, strings.Join(fails, "; "))
		return
	}
	add("sysctl_fs", "security", Pass, strings.Join(okParts, ", "))
}

// findSystemRAMProbeOffset reads /proc/iomem for the first visible non-zero System RAM range so
// /dev/mem STRICT_DEVMEM verification only ever touches ordinary DRAM and never an unclocked SoC
// peripheral MMIO register.
func findSystemRAMProbeOffset(iomemPath string) (int64, bool) {
	f, err := os.Open(iomemPath)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		rangePart, label, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(label) != "System RAM" {
			continue
		}
		startHex, endHex, ok := strings.Cut(strings.TrimSpace(rangePart), "-")
		if !ok {
			continue
		}
		start, err1 := strconv.ParseUint(strings.TrimSpace(startHex), 16, 64)
		end, err2 := strconv.ParseUint(strings.TrimSpace(endHex), 16, 64)
		if err1 != nil || err2 != nil || end <= start || (start == 0 && end == 0) {
			continue
		}
		// Probe past the first 1 MiB (x86 legacy BIOS window) while staying inside [start, end).
		const twoMiB = 2 << 20
		probe := start + twoMiB
		if probe+4 > end {
			probe = start
		}
		if probe+4 <= end && probe <= (1<<63-1) {
			return int64(probe), true
		}
	}
	return 0, false
}

func defaultProbeDevMem(devMemPath string, physAddr int64) error {
	f, err := os.Open(devMemPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var buf [4]byte
	_, err = f.ReadAt(buf[:], physAddr)
	return err
}

// isOpenPermError reports whether err came from os.Open failing due to file permissions (e.g., an
// unprivileged user opening 0600 /dev/mem), as opposed to ReadAt returning EPERM from the kernel's
// CONFIG_STRICT_DEVMEM check after open succeeded.
func isOpenPermError(err error) bool {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Op == "open" && errors.Is(pe.Err, os.ErrPermission) {
		return true
	}
	return false
}

func checkDevMem(env Env, cfg map[string]string, hasCfg, strictMainline bool, add func(string, string, Status, string)) {
	devMem := env.path("dev/mem")
	fi, err := os.Lstat(devMem)
	if errors.Is(err, os.ErrNotExist) {
		add("devmem", "security", Pass, "/dev/mem absent")
		return
	}
	if err != nil {
		add("devmem", "security", Fail, fmt.Sprintf("stat /dev/mem: %v", err))
		return
	}
	if fi.Mode().Perm()&0o007 != 0 {
		add("devmem", "security", Fail, fmt.Sprintf("/dev/mem has world permissions %04o", fi.Mode().Perm()))
		return
	}

	probeFn := env.ProbeDevMem
	if probeFn == nil {
		probeFn = defaultProbeDevMem
	}

	if addr, ok := findSystemRAMProbeOffset(env.path("proc/iomem")); ok {
		probeErr := env.Cache.probeDevMemOnce(devMem, addr, probeFn)
		if probeErr == nil {
			if !strictMainline {
				add("devmem", "security", Skip, "legacy vendor kernel (<6.x, no baseline): STRICT_DEVMEM inactive")
				return
			}
			add("devmem", "security", Fail,
				fmt.Sprintf("/dev/mem permitted reading System RAM at 0x%x (STRICT_DEVMEM inactive)", addr))
			return
		}
		if !isOpenPermError(probeErr) {
			add("devmem", "security", Pass, fmt.Sprintf("/dev/mem System RAM read at 0x%x refused", addr))
			return
		}
		// Caller lacked permission to open /dev/mem (non-root): fall back to Kconfig rather than
		// falsely reporting live STRICT_DEVMEM refusal.
	}

	if hasCfg {
		if cfg["CONFIG_STRICT_DEVMEM"] == "y" || cfg["CONFIG_DEVMEM"] == "n" {
			add("devmem", "security", Pass, "/dev/mem mode ok and CONFIG_STRICT_DEVMEM=y")
			return
		}
		if !strictMainline {
			add("devmem", "security", Skip, "legacy vendor kernel (<6.x, no baseline): CONFIG_STRICT_DEVMEM is not y")
			return
		}
		add("devmem", "security", Fail, "CONFIG_STRICT_DEVMEM is not y")
		return
	}

	add("devmem", "security", Skip, "cannot probe /dev/mem as non-root or /proc/iomem hidden, and no /proc/config.gz")
}

type mountEntry struct {
	dev    string
	target string
	fstype string
	opts   []string
}

func (m mountEntry) hasOpt(want string) bool {
	return slices.Contains(m.opts, want)
}

func parseMounts(path string) ([]mountEntry, map[string]mountEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	var all []mountEntry
	top := map[string]mountEntry{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		m := mountEntry{
			dev:    fields[0],
			target: fields[1],
			fstype: fields[2],
			opts:   strings.Split(fields[3], ","),
		}
		all = append(all, m)
		// The last mount recorded at a target in /proc/mounts is the active top-of-stack mount
		// (above the kernel's initial rootfs entry before switch_root/pivot_root).
		top[m.target] = m
	}
	return all, top, sc.Err()
}

// slotctlRunning reports whether a slotctl process is currently running (e.g. unpacking an OTA
// slot update while /store is temporarily remounted rw).
func slotctlRunning(env Env) bool {
	cmdlines, _ := filepath.Glob(env.path("proc/[0-9]*/cmdline"))
	for _, p := range cmdlines {
		b, err := os.ReadFile(p)
		if err != nil || len(b) == 0 {
			continue
		}
		for _, arg := range strings.Split(string(b), "\x00") {
			if arg != "" && filepath.Base(arg) == "slotctl" {
				return true
			}
		}
	}
	return false
}

// isRawNANDUBIBoard reports whether board stores its slots and userdata on UBIFS over raw NAND
// rather than ext4 on eMMC: the Echo Dot 4th gen (brownie), Echo Pop 1st gen (churro) and the Echo Dot
// 3rd gen's 2019 refresh (crumpet, or doebrite with a clock).
func isRawNANDUBIBoard(board string) bool {
	return board == "brownie" || board == "churro" || board == "crumpet" || board == "doebrite"
}

// ubiRootSource is whether dev is a volume a raw-NAND UBI board's slots are mounted from, with the
// ones it may be for a failure's text.
func ubiRootSource(board, dev string) (want string, ok bool) {
	if board == "crumpet" || board == "doebrite" {
		return crumpetSource(dev)
	}
	return "ubi0:userdata or ubi0:system_b", dev == "ubi0:userdata" || dev == "ubi0:system_b"
}

// ubiStoreSource is ubiRootSource for the store.
func ubiStoreSource(board, dev string) (want string, ok bool) {
	if board == "crumpet" || board == "doebrite" {
		return crumpetSource(dev)
	}
	return "ubi0:userdata", dev == "ubi0:userdata"
}

// crumpetSource is both for the 2019 Echo Dot 3rd gen, which keeps its slots and its store in Fire OS's
// spare system volume. init-crumpet finds that volume by its name, so the UBI device's number is not
// checked (ubi1 on the unit this was read on).
func crumpetSource(dev string) (want string, ok bool) {
	ubi, volume, _ := strings.Cut(dev, ":")
	return "system_b on a ubi device", strings.HasPrefix(ubi, "ubi") && volume == "system_b"
}

// imageSlotFails checks the root of an Echo Dot 4th gen whose slots are SquashFS images (init-brownie's
// mount_slot): an overlay of the read-only image and a tmpfs, both kept mounted under /.t5, so nothing
// written to / reaches the flash.
func imageSlotFails(root mountEntry, top map[string]mountEntry) []string {
	var fails []string
	for _, o := range []string{"lowerdir=/.t5/lower", "upperdir=/.t5/upper/u"} {
		if !root.hasOpt(o) {
			fails = append(fails, "/ is an overlay without "+o)
		}
	}
	if m, ok := top["/.t5/lower"]; !ok || m.fstype != "squashfs" || !m.hasOpt("ro") {
		fails = append(fails, "/.t5/lower is not a read-only squashfs mount")
	}
	if m, ok := top["/.t5/upper"]; !ok || m.fstype != "tmpfs" {
		fails = append(fails, "/.t5/upper is not a tmpfs mount")
	}
	return fails
}

// ramRoot is whether / is the RAM filesystem the kernel unpacks its initramfs into, where that is the whole
// system: the Echo Plus 2nd gen (lidar). Nothing written there reaches the flash.
func ramRoot(board string, root mountEntry) bool {
	return board == "lidar" && slices.Contains([]string{"rootfs", "tmpfs", "ramfs"}, root.fstype)
}

func checkRootAndTmpfsMounts(env Env, add func(string, string, Status, string)) {
	all, top, err := parseMounts(env.path("proc/mounts"))
	if err != nil {
		add("mounts_root_and_tmpfs", "emmc", Fail, fmt.Sprintf("reading /proc/mounts: %v", err))
		return
	}

	var fails []string
	for _, m := range all {
		if m.fstype == "debugfs" {
			fails = append(fails, "debugfs mounted at "+m.target)
		}
	}

	otaActive := false
	rootMnt, ok := top["/"]
	// Raw-NAND UBI Dot boards (Echo Dot 4th gen brownie, Echo Pop 1st gen churro, the Echo Dot 3rd gen's
	// 2019 refresh crumpet) boot a slot that is a directory of the store on UBIFS: root and /store are read-write UBIFS with noatime by design,
	// written only by root (boot.sh, slotctl). The tmpfs, debugfs and world-writable checks after this
	// still apply as on every board.
	ubiSlots, imageRoot, inRAM := isRawNANDUBIBoard(env.board()), false, false
	if !ok {
		fails = append(fails, "/ missing from /proc/mounts")
	} else if ubiSlots {
		if imageRoot = env.board() == "brownie" && rootMnt.fstype == "overlay"; imageRoot {
			fails = append(fails, imageSlotFails(rootMnt, top)...)
		} else if rootMnt.fstype != "ubifs" {
			fails = append(fails, fmt.Sprintf("/ is %s (want the slot on ubifs)", rootMnt.fstype))
		} else {
			if want, ok := ubiRootSource(env.board(), rootMnt.dev); !ok {
				fails = append(fails, fmt.Sprintf("/ source is %s (want %s)", rootMnt.dev, want))
			}
			if !rootMnt.hasOpt("noatime") {
				fails = append(fails, "/ missing noatime")
			}
		}
		otaActive = true // the store is read-write too: the same slot layout
	} else if inRAM = ramRoot(env.board(), rootMnt); inRAM {
		otaActive = true // the store is a folder of /data (boot.sh), read-write as /data is
		if m, ok := top["/store"]; ok && !m.hasOpt("noatime") {
			fails = append(fails, "/store missing noatime")
		}
	} else if !rootMnt.hasOpt("ro") {
		otaActive = slotctlRunning(env)
		if !otaActive {
			fails = append(fails, fmt.Sprintf("/ mounted %s (%s), want ro", strings.Join(rootMnt.opts, ","), rootMnt.fstype))
		}
	}

	if storeMnt, hasStore := top["/store"]; hasStore {
		if ubiSlots {
			if storeMnt.fstype != "ubifs" {
				fails = append(fails, fmt.Sprintf("/store is %s (want ubifs)", storeMnt.fstype))
			} else {
				if want, ok := ubiStoreSource(env.board(), storeMnt.dev); !ok {
					fails = append(fails, fmt.Sprintf("/store source is %s (want %s)", storeMnt.dev, want))
				}
				if !storeMnt.hasOpt("noatime") {
					fails = append(fails, "/store missing noatime")
				}
			}
		} else if !storeMnt.hasOpt("ro") && !otaActive && !slotctlRunning(env) {
			fails = append(fails, "/store is not mounted ro")
		}
	} else if ubiSlots {
		fails = append(fails, "/store missing from /proc/mounts")
	}

	for _, ramDir := range []string{"/run", "/tmp", "/var/log", "/var/tmp", "/dev/shm"} {
		m, ok := top[ramDir]
		if !ok {
			fails = append(fails, ramDir+" is not a tmpfs mount")
			continue
		}
		if m.fstype != "tmpfs" {
			fails = append(fails, fmt.Sprintf("%s mounted on %s (want tmpfs)", ramDir, m.fstype))
		}
	}

	for _, rootOwnedDir := range []string{"run", "var/log"} {
		if fi, statErr := os.Lstat(env.path(rootOwnedDir)); statErr == nil {
			if fi.Mode().Perm()&0o002 != 0 {
				fails = append(fails, fmt.Sprintf("/%s is world-writable (%04o)", rootOwnedDir, fi.Mode().Perm()))
			}
		}
	}

	if len(fails) > 0 {
		add("mounts_root_and_tmpfs", "emmc", Fail, strings.Join(fails, "; "))
		return
	}
	if imageRoot {
		add("mounts_root_and_tmpfs", "emmc", Pass, "/ a read-only image with its changes in RAM; /run, /tmp, /var/log, /var/tmp, /dev/shm on tmpfs; no debugfs")
		return
	}
	if inRAM {
		add("mounts_root_and_tmpfs", "emmc", Pass, "/ in RAM; /run, /tmp, /var/log, /var/tmp, /dev/shm on tmpfs; no debugfs")
		return
	}
	if ubiSlots {
		add("mounts_root_and_tmpfs", "emmc", Pass, "/ a slot on ubifs; /run, /tmp, /var/log, /var/tmp, /dev/shm on tmpfs; no debugfs")
		return
	}
	add("mounts_root_and_tmpfs", "emmc", Pass, "/ ro; /run, /tmp, /var/log, /var/tmp, /dev/shm on tmpfs; no debugfs")
}

func activeBluetoothCachePaths(env Env) []string {
	btSysDir := env.path("sys/class/bluetooth")
	if fi, err := os.Stat(btSysDir); err == nil && fi.IsDir() {
		addrFiles, _ := filepath.Glob(filepath.Join(btSysDir, "*/address"))
		if len(addrFiles) == 0 {
			if hcis, _ := filepath.Glob(filepath.Join(btSysDir, "hci*")); len(hcis) == 0 {
				return nil // no controller up: no cache is being written
			}
			// Current kernels have no address attribute under hci*: every cache dir is checked.
			all, _ := filepath.Glob(env.path("var/lib/bluetooth/*/cache"))
			return all
		}
		var paths []string
		seen := map[string]bool{}
		for _, af := range addrFiles {
			addr := strings.ToUpper(readTrim(af))
			if addr == "" || addr == "00:00:00:00:00:00" || seen[addr] {
				continue
			}
			seen[addr] = true
			cp := env.path("var/lib/bluetooth/" + addr + "/cache")
			if cfi, cerr := os.Lstat(cp); cerr == nil && cfi.IsDir() {
				paths = append(paths, cp)
			}
		}
		return paths
	}
	all, _ := filepath.Glob(env.path("var/lib/bluetooth/*/cache"))
	return all
}

func checkUserdataEmmcMounts(env Env, strictMainline bool, add func(string, string, Status, string)) {
	_, top, err := parseMounts(env.path("proc/mounts"))
	if err != nil {
		add("mounts_userdata_emmc", "emmc", Fail, fmt.Sprintf("reading /proc/mounts: %v", err))
		return
	}

	var fails []string
	dataMnt, hasData := top["/data"]
	// Raw-NAND UBI Dot boards (brownie, churro, crumpet): /data is UBIFS on raw NAND (UBI wear-levels it; no
	// commit= or discard options).
	ubiData := isRawNANDUBIBoard(env.board())
	if !hasData {
		fails = append(fails, "/data is not mounted")
	} else if ubiData {
		if dataMnt.fstype != "ubifs" {
			fails = append(fails, fmt.Sprintf("/data is %s (want ubifs)", dataMnt.fstype))
		}
		if !dataMnt.hasOpt("noatime") {
			fails = append(fails, "/data missing noatime")
		}
	} else {
		if dataMnt.fstype != "ext4" {
			fails = append(fails, fmt.Sprintf("/data is %s (want ext4)", dataMnt.fstype))
		}
		if strictMainline {
			if !dataMnt.hasOpt("noatime") {
				fails = append(fails, "/data missing noatime")
			}
			if !dataMnt.hasOpt("commit=60") {
				fails = append(fails, "/data missing commit=60")
			}
		} else if !dataMnt.hasOpt("noatime") && !dataMnt.hasOpt("relatime") {
			fails = append(fails, "/data missing noatime/relatime")
		}
		if dataMnt.hasOpt("discard") {
			fails = append(fails, "/data has continuous discard mount option (scheduled trim required)")
		}
	}

	for _, extra := range []string{"/store/userdata", "/userdata"} {
		m, ok := top[extra]
		if !ok || m.fstype != "ext4" {
			continue
		}
		if strictMainline {
			if !m.hasOpt("noatime") {
				fails = append(fails, extra+" missing noatime")
			}
			if !m.hasOpt("commit=60") {
				fails = append(fails, extra+" missing commit=60")
			}
		}
		if m.hasOpt("discard") {
			fails = append(fails, extra+" has discard mount option")
		}
	}

	missingBTCache := false
	for _, cachePath := range activeBluetoothCachePaths(env) {
		fi, statErr := os.Lstat(cachePath)
		if statErr != nil || !fi.IsDir() {
			continue
		}
		rel, relErr := filepath.Rel(env.root(), cachePath)
		if relErr != nil {
			continue
		}
		mntTarget := "/" + filepath.ToSlash(rel)
		if m, ok := top[mntTarget]; !ok || m.fstype != "tmpfs" {
			missingBTCache = true
		}
	}
	if missingBTCache {
		// Redact the adapter directory name so CLI and boot.log output never leak a raw BT MAC.
		fails = append(fails, "/var/lib/bluetooth/<adapter>/cache is not mounted on tmpfs")
	}

	if len(fails) > 0 {
		add("mounts_userdata_emmc", "emmc", Fail, strings.Join(fails, "; "))
		return
	}
	if ubiData {
		add("mounts_userdata_emmc", "emmc", Pass, "/data ubifs with noatime, BT cache in RAM")
		return
	}
	add("mounts_userdata_emmc", "emmc", Pass, "/data ext4 with noatime and commit=60, no discard, BT cache in RAM")
}

func checkSwapAndPstore(env Env, add func(string, string, Status, string)) {
	var fails []string
	var swaps []string

	if b, err := os.ReadFile(env.path("proc/swaps")); err == nil {
		for i, raw := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if i == 0 || strings.TrimSpace(raw) == "" {
				continue // skip header line
			}
			fields := strings.Fields(raw)
			if len(fields) == 0 {
				continue
			}
			dev := fields[0]
			swaps = append(swaps, dev)
			if !strings.HasPrefix(dev, "/dev/zram") {
				fails = append(fails, "flash/non-zram swap active: "+dev)
				continue
			}
			base := filepath.Base(dev)
			backing := readTrim(env.path("sys/block/" + base + "/backing_dev"))
			if backing != "" && backing != "none" {
				fails = append(fails, fmt.Sprintf("%s writeback backing_dev=%s", base, backing))
			}
		}
	}

	blkdev := readTrim(env.path("sys/module/pstore_blk/parameters/blkdev"))
	if blkdev != "" && blkdev != "(null)" && blkdev != "none" {
		fails = append(fails, "pstore_blk writes to "+blkdev)
	}

	if len(fails) > 0 {
		add("swap_and_pstore", "emmc", Fail, strings.Join(fails, "; "))
		return
	}
	if len(swaps) == 0 {
		add("swap_and_pstore", "emmc", Pass, "no flash swap; no pstore_blk")
		return
	}
	add("swap_and_pstore", "emmc", Pass, fmt.Sprintf("zram-only swap (%s); no pstore_blk", strings.Join(swaps, ",")))
}

func checkEmmcStat(env Env, isMainline, hasBaseline bool, add func(string, string, Status, string)) {
	devs, _ := filepath.Glob(env.path("sys/block/mmcblk*"))
	sort.Strings(devs)
	var flashDev string
	for _, d := range devs {
		name := filepath.Base(d)
		if _, err := strconv.Atoi(strings.TrimPrefix(name, "mmcblk")); err != nil {
			continue
		}
		if readTrim(filepath.Join(d, "device/type")) == "MMC" {
			flashDev = name
			break
		}
	}
	if flashDev == "" {
		if isRawNANDUBIBoard(env.board()) {
			add("emmc_stat", "emmc", Skip, "raw NAND / UBI board (no eMMC block device)")
		} else if hasBaseline || env.RequireMainline {
			add("emmc_stat", "emmc", Fail, "no eMMC device (sys/block/mmcblk*/device/type == MMC)")
		} else {
			add("emmc_stat", "emmc", Skip, "no eMMC block device present")
		}
		return
	}

	statBody := readTrim(env.path("sys/block/" + flashDev + "/stat"))
	fields := strings.Fields(statBody)
	if len(fields) < 7 {
		add("emmc_stat", "emmc", Fail, fmt.Sprintf("/sys/block/%s/stat has %d fields (need >=7)", flashDev, len(fields)))
		return
	}
	if _, err := strconv.ParseUint(fields[6], 10, 64); err != nil {
		add("emmc_stat", "emmc", Fail, fmt.Sprintf("/sys/block/%s/stat field 7 invalid: %v", flashDev, err))
		return
	}
	if isMainline && len(fields) < 15 {
		add("emmc_stat", "emmc", Fail,
			fmt.Sprintf("/sys/block/%s/stat has %d fields (mainline 6.18 requires >=15 for separate discard accounting)", flashDev, len(fields)))
		return
	}
	if len(fields) >= 15 {
		if _, err := strconv.ParseUint(fields[13], 10, 64); err != nil {
			add("emmc_stat", "emmc", Fail, fmt.Sprintf("/sys/block/%s/stat field 14 invalid: %v", flashDev, err))
			return
		}
		add("emmc_stat", "emmc", Pass,
			fmt.Sprintf("%s stat readable (%d fields, discards separated from writes)", flashDev, len(fields)))
		return
	}
	add("emmc_stat", "emmc", Pass, fmt.Sprintf("%s stat readable (%d fields, legacy trim-offset mode)", flashDev, len(fields)))
}

func checkWorldWritableNodes(ctx context.Context, env Env, strictMainline bool, add func(string, string, Status, string)) {
	if err := ctx.Err(); err != nil {
		add("world_writable_nodes", "security", Fail, "world-writable scan canceled: "+err.Error())
		return
	}

	var bad []string
	var truncated []string
	var canceledErr error
	totalScanned := 0

	for _, sub := range []string{"sys/module", "proc/driver", "proc/net", "proc/idme"} {
		rootDir := env.path(sub)
		// /proc/net is a link to self/net: walk where a root links to (WalkDir never follows one).
		if real, err := filepath.EvalSymlinks(rootDir); err == nil {
			rootDir = real
		}
		fi, err := os.Stat(rootDir)
		if err != nil || !fi.IsDir() {
			continue
		}
		rootScanned := 0
		_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				canceledErr = err
				return fs.SkipAll
			}
			if walkErr != nil {
				return nil
			}
			if rootScanned >= maxNodeScanEntriesPerRoot {
				truncated = append(truncated, "/"+sub)
				return fs.SkipAll
			}
			rootScanned++
			totalScanned++
			// Never follow symlinks: proc/sys symlinks always report 0777 on Lstat.
			if d.Type()&fs.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				return nil
			}
			if info.Mode().Perm()&0o002 != 0 {
				rel, relErr := filepath.Rel(env.root(), p)
				if relErr != nil {
					rel = p
				}
				bad = append(bad, fmt.Sprintf("/%s (%04o)", filepath.ToSlash(rel), info.Mode().Perm()))
			}
			return nil
		})
		if canceledErr != nil {
			break
		}
	}

	if canceledErr != nil {
		add("world_writable_nodes", "security", Fail, "world-writable scan canceled: "+canceledErr.Error())
		return
	}

	if strictMainline {
		if fi, err := os.Lstat(env.path("proc/net/wlan")); err == nil && !fi.IsDir() {
			bad = append(bad, "/proc/net/wlan vendor debug node present in release kernel")
		}
	}

	if len(bad) > 0 {
		if !strictMainline {
			add("world_writable_nodes", "security", Skip,
				fmt.Sprintf("legacy vendor kernel (<6.x, no baseline): %d vendor world-writable node(s)", len(bad)))
			return
		}
		sort.Strings(bad)
		if len(bad) > 5 {
			bad = append(bad[:5], fmt.Sprintf("+%d more", len(bad)-5))
		}
		add("world_writable_nodes", "security", Fail, "world-writable/debug kernel nodes: "+strings.Join(bad, ", "))
		return
	}
	if len(truncated) > 0 {
		add("world_writable_nodes", "security", Fail,
			"world-writable scan hit entry cap under "+strings.Join(truncated, ", "))
		return
	}
	add("world_writable_nodes", "security", Pass, fmt.Sprintf("0 world-writable kernel nodes (%d entries scanned)", totalScanned))
}

func isLoopbackProcHex(hexAddr string, isV6 bool) bool {
	hexAddr = strings.ToUpper(strings.TrimSpace(hexAddr))
	if !isV6 {
		if len(hexAddr) != 8 {
			return false
		}
		v, err := strconv.ParseUint(hexAddr, 16, 32)
		if err != nil {
			return false
		}
		// Linux /proc/net/tcp prints __be32 as host-order %08X: on little-endian CPUs 127.0.0.1 is
		// 0100007F (low byte 0x7f).
		return byte(v) == 127
	}
	if len(hexAddr) != 32 {
		return false
	}
	// IPv6 ::1 on little-endian (%08X per 32-bit word) is 00000000000000000000000001000000
	// (and 00000000000000000000000000000001 on big-endian). IPv4-mapped ::ffff:127.x.y.z has
	// words 0..1 == 0, word 2 == FFFF0000 (or 0000FFFF), and word 3 loopback IPv4.
	if hexAddr == "00000000000000000000000001000000" || hexAddr == "00000000000000000000000000000001" {
		return true
	}
	if strings.HasPrefix(hexAddr, "0000000000000000FFFF0000") || strings.HasPrefix(hexAddr, "00000000000000000000FFFF") {
		return isLoopbackProcHex(hexAddr[24:], false)
	}
	return false
}

// isTailnetProcHex reports whether hexAddr is bound specifically to an RFC 6598 CGNAT (/10) IPv4
// address or fd7a:115c:a1e0::/48 IPv6 ULA (used by tailscaled's PeerAPI / NetBird).
func isTailnetProcHex(hexAddr string, isV6 bool) bool {
	hexAddr = strings.ToUpper(strings.TrimSpace(hexAddr))
	if !isV6 {
		if len(hexAddr) != 8 {
			return false
		}
		v, err := strconv.ParseUint(hexAddr, 16, 32)
		if err != nil {
			return false
		}
		return byte(v) == 100 && (byte(v>>8)&0xC0) == 64
	}
	if len(hexAddr) != 32 {
		return false
	}
	return strings.HasPrefix(hexAddr, "5C117AFD") || strings.HasPrefix(hexAddr, "FD7A115C")
}

func readEphemeralPortFloor(env Env) int {
	body := readTrim(env.path("proc/sys/net/ipv4/ip_local_port_range"))
	fields := strings.Fields(body)
	if len(fields) >= 1 {
		if lo, err := strconv.Atoi(fields[0]); err == nil && lo >= 1024 && lo <= 65535 {
			return lo
		}
	}
	return 32768
}

type procSocket struct {
	Port        int
	UID         int
	HasUID      bool
	TailnetOnly bool
	Inodes      []string // every socket listening on the port; empty when one of them is not known
}

// joinInodes is every socket of a and b, or none when either has one that is not known.
func joinInodes(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	return append(append([]string(nil), a...), b...)
}

func parseProcNetSockets(path string, isV6 bool, wantState string) ([]procSocket, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	if fi, stErr := f.Stat(); stErr != nil {
		return nil, true, stErr
	} else if fi.IsDir() {
		return nil, true, fmt.Errorf("%s is a directory", path)
	}

	byPort := map[int]procSocket{}
	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || !strings.EqualFold(fields[3], wantState) {
			continue
		}
		addrHex, portHex, ok := strings.Cut(fields[1], ":")
		if !ok || isLoopbackProcHex(addrHex, isV6) {
			continue
		}
		port64, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil || port64 == 0 {
			continue
		}
		port := int(port64)
		uid := 0
		hasUID := false
		if len(fields) >= 8 {
			if u, uErr := strconv.Atoi(fields[7]); uErr == nil {
				uid = u
				hasUID = true
			}
		}
		var inodes []string
		if len(fields) >= 10 && fields[9] != "0" {
			inodes = []string{fields[9]}
		}
		tailnet := isTailnetProcHex(addrHex, isV6)
		if prev, exists := byPort[port]; exists {
			// If a port listens on both a tailnet IP and wildcard/LAN, it is NOT tailnet-only.
			if !tailnet {
				prev.TailnetOnly = false
			}
			if !prev.HasUID && hasUID {
				prev.UID = uid
				prev.HasUID = true
			}
			prev.Inodes = joinInodes(prev.Inodes, inodes)
			byPort[port] = prev
		} else {
			byPort[port] = procSocket{
				Port:        port,
				UID:         uid,
				HasUID:      hasUID,
				TailnetOnly: tailnet,
				Inodes:      inodes,
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, true, err
	}
	out := make([]procSocket, 0, len(byPort))
	for _, s := range byPort {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, true, nil
}

type addonPortRange struct {
	proto string
	lo    int
	hi    int
}

func loadAddonPortRanges(env Env) []addonPortRange {
	manifests, _ := filepath.Glob(env.path("data/techo5-addons/*/addon.json"))
	var out []addonPortRange
	for _, mf := range manifests {
		b, err := os.ReadFile(mf)
		if err != nil {
			continue
		}
		var parsed struct {
			Ports []struct {
				Proto string `json:"proto"`
				Port  int    `json:"port"`
				From  int    `json:"from"`
				To    int    `json:"to"`
			} `json:"ports"`
		}
		if json.Unmarshal(b, &parsed) != nil {
			continue
		}
		for _, p := range parsed.Ports {
			proto := strings.ToLower(strings.TrimSpace(p.Proto))
			if proto != "tcp" && proto != "udp" {
				continue
			}
			lo, hi := p.Port, p.Port
			if lo == 0 {
				lo, hi = p.From, p.To
			}
			if lo < 1 || hi < lo || hi > 65535 {
				continue
			}
			out = append(out, addonPortRange{proto: proto, lo: lo, hi: hi})
		}
	}
	return out
}

func addonAllowsPort(ranges []addonPortRange, proto string, port int) bool {
	if port == 22 || port == 5555 {
		return false
	}
	for _, r := range ranges {
		if r.proto == proto && port >= r.lo && port <= r.hi {
			return true
		}
	}
	return false
}

func lookupPasswdUID(passwdPath, user string) (int, bool) {
	b, err := os.ReadFile(passwdPath)
	if err != nil {
		return 0, false
	}
	prefix := user + ":"
	for _, ln := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(ln, prefix) {
			continue
		}
		parts := strings.Split(ln, ":")
		if len(parts) >= 3 {
			if uid, uErr := strconv.Atoi(parts[2]); uErr == nil {
				return uid, true
			}
		}
	}
	return 0, false
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func trustedBenchPIDFile(env Env, path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	if st.Uid == 0 {
		return true
	}
	return !env.IsDefaultRoot() && st.Uid == uint32(os.Geteuid())
}

// StartTime is when process pid started, in clock ticks since the boot (field 22 of its stat under proc).
// With the number it names one process: a number alone is given out again.
func StartTime(proc string, pid int) (string, error) {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", err
	}
	// The name, field 2, is in parentheses and can hold spaces and parentheses of its own.
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 20 {
		return "", fmt.Errorf("process %d: no start time in its stat", pid)
	}
	return f[19], nil
}

// phoneLine is the process and port the phone's TCP or TLS line says it listens on (feature/phone's
// portRecord), or zeros, also when that process is gone: the one with its number now has to be the
// daemon's user's and to have started when the record says.
func phoneLine(env Env) (pid, port int) {
	path := env.path("run/techo5/sip-port")
	if !trustedBenchPIDFile(env, path) {
		return 0, 0
	}
	f := strings.Fields(readTrim(path))
	if len(f) != 3 {
		return 0, 0
	}
	pid, err1 := strconv.Atoi(f[0])
	port, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || pid <= 0 || port <= 0 {
		return 0, 0
	}
	if start, err := StartTime(env.path("proc"), pid); err != nil || start != f[2] {
		return 0, 0
	}
	if !trustedOwner(env, env.path(fmt.Sprintf("proc/%d", pid))) {
		return 0, 0
	}
	return pid, port
}

// isPhoneLine reports whether sock is the phone's own listener: the port the phone recorded, one the
// kernel hands out, with every socket on it held by the process that recorded it.
func isPhoneLine(env Env, sock procSocket, ephemeralFloor int) bool {
	if sock.Port < ephemeralFloor || len(sock.Inodes) == 0 {
		return false
	}
	pid, port := phoneLine(env)
	if port != sock.Port {
		return false
	}
	dir := env.path(fmt.Sprintf("proc/%d/fd", pid))
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	held := map[string]bool{}
	for _, fd := range fds {
		if to, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil {
			held[to] = true
		}
	}
	for _, inode := range sock.Inodes {
		if !held["socket:["+inode+"]"] {
			return false
		}
	}
	return true
}

// trustedOwner reports whether path is root's, or in a test's root the tester's.
func trustedOwner(env Env, path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || !env.IsDefaultRoot() && st.Uid == uint32(os.Geteuid()))
}

func allowedTCPPort(sock procSocket, env Env, ephemeralFloor int, streamingUID int, hasStreamingUID, hasTailnet, benchSSH bool, addonPorts []addonPortRange) bool {
	// Never allow adb over TCP on Linux images, regardless of AirPlay 2 or add-ons.
	if sock.Port == 5555 && !env.OnAndroid {
		return false
	}
	switch sock.Port {
	case 6053, 8181, 8443, 8928, 8940, 5000, 7000, 4070, 8554: // 8443: the setup page over HTTPS
		return true
	case 22:
		return env.SSHEnabled || benchSSH
	}
	if boardTCPPort(sock.Port) {
		return true
	}
	if hasTailnet && sock.TailnetOnly {
		return true
	}
	if env.AirPlay2Active && sock.Port >= ephemeralFloor {
		if !hasStreamingUID || !sock.HasUID || sock.UID == streamingUID {
			return true
		}
	}
	return addonAllowsPort(addonPorts, "tcp", sock.Port) || isPhoneLine(env, sock, ephemeralFloor)
}

func allowedUDPPort(sock procSocket, ephemeralFloor int, hasTailnet bool, addonPorts []addonPortRange) bool {
	if sock.Port >= ephemeralFloor {
		return true
	}
	switch sock.Port {
	case 53, 67, 68, 319, 320, 546, 1900, 3702, 5060, 5353, 41641:
		return true
	}
	if sock.Port >= 6001 && sock.Port <= 6010 {
		return true
	}
	if hasTailnet && sock.TailnetOnly {
		return true
	}
	return addonAllowsPort(addonPorts, "udp", sock.Port)
}

func mergeSocketTables(a, b []procSocket) []procSocket {
	merged := map[int]procSocket{}
	for _, s := range append(append([]procSocket(nil), a...), b...) {
		if prev, ok := merged[s.Port]; ok {
			if !s.TailnetOnly {
				prev.TailnetOnly = false
			}
			if !prev.HasUID && s.HasUID {
				prev.UID = s.UID
				prev.HasUID = true
			}
			prev.Inodes = joinInodes(prev.Inodes, s.Inodes)
			merged[s.Port] = prev
		} else {
			merged[s.Port] = s
		}
	}
	out := make([]procSocket, 0, len(merged))
	for _, s := range merged {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

func checkOpenPorts(env Env, add func(string, string, Status, string)) {
	tcp4, ok1, err1 := parseProcNetSockets(env.path("proc/net/tcp"), false, "0A")
	tcp6, ok2, err2 := parseProcNetSockets(env.path("proc/net/tcp6"), true, "0A")
	udp4, ok3, err3 := parseProcNetSockets(env.path("proc/net/udp"), false, "07")
	udp6, ok4, err4 := parseProcNetSockets(env.path("proc/net/udp6"), true, "07")
	for _, rErr := range []error{err1, err2, err3, err4} {
		if rErr != nil {
			add("open_ports", "security", Fail, fmt.Sprintf("reading /proc/net socket table: %v", rErr))
			return
		}
	}
	if !ok1 && !ok2 && !ok3 && !ok4 {
		add("open_ports", "security", Fail, "/proc/net/{tcp,udp} unavailable")
		return
	}

	ephemeralFloor := readEphemeralPortFloor(env)
	streamingUID, hasStreamingUID := lookupPasswdUID(env.path("etc/passwd"), "streaming")
	hasTailnet := dirExists(env.path("sys/class/net/tailscale0")) || dirExists(env.path("sys/class/net/netbird0"))
	benchSSH := trustedBenchPIDFile(env, env.path("run/dropbear-bench.pid"))
	addonPorts := loadAddonPortRanges(env)

	var unexpected []string
	var openTCP []string

	for _, s := range mergeSocketTables(tcp4, tcp6) {
		openTCP = append(openTCP, strconv.Itoa(s.Port)+"/tcp")
		if !allowedTCPPort(s, env, ephemeralFloor, streamingUID, hasStreamingUID, hasTailnet, benchSSH, addonPorts) {
			if s.Port == 22 && !env.SSHEnabled {
				unexpected = append(unexpected, "22/tcp (listening while SSH switch is off)")
			} else if s.Port == 5555 && !env.OnAndroid {
				unexpected = append(unexpected, "5555/tcp (adb listening on Linux image)")
			} else {
				unexpected = append(unexpected, strconv.Itoa(s.Port)+"/tcp")
			}
		}
	}

	for _, s := range mergeSocketTables(udp4, udp6) {
		if !allowedUDPPort(s, ephemeralFloor, hasTailnet, addonPorts) {
			unexpected = append(unexpected, strconv.Itoa(s.Port)+"/udp")
		}
	}

	if len(unexpected) > 0 {
		add("open_ports", "security", Fail, "unexpected non-loopback listeners: "+strings.Join(unexpected, ", "))
		return
	}
	if len(openTCP) == 0 {
		add("open_ports", "security", Pass, "no unexpected non-loopback listeners")
		return
	}
	add("open_ports", "security", Pass, "allowed listeners only ("+strings.Join(openTCP, ", ")+")")
}

func defaultQueryWPACLI(ctx context.Context, ctrlDir, iface string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "wpa_cli", "-p", ctrlDir, "-i", iface, "status").CombinedOutput()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func checkWifiSecurity(ctx context.Context, env Env, add func(string, string, Status, string)) {
	query := env.QueryWPACLI
	if query == nil {
		ctrlDir := env.path("run/wpa")
		if _, err := os.Stat(ctrlDir); err != nil {
			if env.RequireWPA3 {
				add("wifi_security", "security", Fail, "no wpa_supplicant socket while --require-wpa3 is set")
			} else {
				add("wifi_security", "security", Skip, "no wpa_supplicant socket")
			}
			return
		}
		iface := env.wifiIface()
		query = func(c context.Context) (string, error) {
			return defaultQueryWPACLI(c, ctrlDir, iface)
		}
	}

	raw, err := query(ctx)
	if err != nil {
		if env.RequireWPA3 {
			add("wifi_security", "security", Fail, fmt.Sprintf("wpa_cli status failed: %v", err))
		} else {
			add("wifi_security", "security", Skip, "wpa_cli status unavailable")
		}
		return
	}

	var state, keyMgmt, pairwise, pmf string
	for _, ln := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		if !ok {
			continue
		}
		// Never copy ssid, bssid, or ip_address out of wpa_cli status.
		switch k {
		case "wpa_state":
			state = strings.ToUpper(strings.TrimSpace(v))
		case "key_mgmt":
			keyMgmt = strings.ToUpper(strings.TrimSpace(v))
		case "pairwise_cipher":
			pairwise = strings.ToUpper(strings.TrimSpace(v))
		case "pmf", "ieee80211w":
			pmf = strings.TrimSpace(v)
		}
	}

	if state != "COMPLETED" {
		if env.RequireWPA3 {
			add("wifi_security", "security", Fail, fmt.Sprintf("Wi-Fi state=%q (need COMPLETED with SAE)", state))
		} else {
			add("wifi_security", "security", Skip, fmt.Sprintf("Wi-Fi state=%q", state))
		}
		return
	}

	// An open network is the owner's choice, not the device's: it is said, and not passed, but it does
	// not fail the check either, which on a kernel trial would roll the kernel back for it.
	if keyMgmt == "NONE" && (pairwise == "" || pairwise == "NONE") && !env.RequireWPA3 {
		add("wifi_security", "security", Skip, "open Wi-Fi network (no encryption)")
		return
	}

	if strings.Contains(keyMgmt, "WEP") || keyMgmt == "WPA-NONE" ||
		strings.Contains(pairwise, "WEP") || pairwise == "TKIP" {
		add("wifi_security", "security", Fail,
			fmt.Sprintf("weak Wi-Fi security in use: key_mgmt=%s cipher=%s", keyMgmt, pairwise))
		return
	}

	if env.RequireWPA3 && !strings.Contains(keyMgmt, "SAE") {
		add("wifi_security", "security", Fail,
			fmt.Sprintf("--require-wpa3 set, but active key_mgmt=%s", keyMgmt))
		return
	}

	detail := fmt.Sprintf("key_mgmt=%s cipher=%s", keyMgmt, pairwise)
	if pmf != "" {
		detail += " pmf=" + pmf
	}
	add("wifi_security", "security", Pass, detail)
}
