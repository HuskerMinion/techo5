// Package seccheck verifies a running TECHO5 Linux unit's live kernel hardening and eMMC-wear
// protections against its board baseline (docs/security.md and docs/mainline-plan.md). Everything
// here only reads procfs, sysfs, devfs, and the image's baseline files; nothing writes to flash or
// changes what the device is doing.
package seccheck

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Exception describes one Kconfig option where a board intentionally differs from upstream
// kernel/configs/hardening.config or KSPP defaults.
type Exception struct {
	Actual            string `json:"actual"`
	UpstreamHardening string `json:"upstream_hardening"`
	Reason            string `json:"reason"`
}

// Baseline is the normalized per-board kernel Kconfig baseline.
type Baseline struct {
	Board                string               `json:"board"`
	SoC                  string               `json:"soc"`
	Arch                 string               `json:"arch,omitempty"`
	KernelSeries         string               `json:"kernel_series"`
	RequiredEnabled      map[string][]string  `json:"-"`
	RequiredValues       map[string]string    `json:"required_values"`
	RequiredDisabled     []string             `json:"required_disabled"`
	DocumentedExceptions map[string]Exception `json:"documented_exceptions"`
}

type rawBaselineFile struct {
	Board                string               `json:"board"`
	SoC                  string               `json:"soc"`
	Arch                 string               `json:"arch"`
	KernelSeries         string               `json:"kernel_series"`
	RequiredEnabled      map[string]any       `json:"required_enabled"`
	RequiredValues       map[string]string    `json:"required_values"`
	RequiredDisabled     []string             `json:"required_disabled"`
	DocumentedExceptions map[string]Exception `json:"documented_exceptions"`
	// Alternate expected_results + waivers schema used by some board recipes.
	ExpectedResults   map[string]string `json:"expected_results"`
	Waivers           map[string]string `json:"waivers"`
	ArchNotApplicable map[string]string `json:"arch_not_applicable"`
}

// referenceDesired maps every Kconfig option in upstream kernel/configs/hardening.config and
// tools/linux/mainline/hardening_report.py REFERENCE_CHECKS to its desired state(s) so Go and
// Python interpret expected_results baselines identically.
var referenceDesired = map[string][]string{
	// Enabled ("y") controls from upstream hardening.config + KSPP reference catalog.
	"CONFIG_ARM64_BTI":                       {"y"},
	"CONFIG_ARM64_E0PD":                      {"y"},
	"CONFIG_ARM64_PAN":                       {"y"},
	"CONFIG_ARM64_PTR_AUTH":                  {"y"},
	"CONFIG_ARM64_PTR_AUTH_KERNEL":           {"y"},
	"CONFIG_ARM64_SW_TTBR0_PAN":              {"y"},
	"CONFIG_ARM64_UAO":                       {"y"},
	"CONFIG_BLOCK":                           {"y"},
	"CONFIG_BPF_JIT_ALWAYS_ON":               {"y"},
	"CONFIG_BPF_UNPRIV_DEFAULT_OFF":          {"y"},
	"CONFIG_BUG":                             {"y"},
	"CONFIG_BUG_ON_DATA_CORRUPTION":          {"y"},
	"CONFIG_CFI":                             {"y"},
	"CONFIG_CFI_CLANG":                       {"y"},
	"CONFIG_CPU_SW_DOMAIN_PAN":               {"y"},
	"CONFIG_CROSS_MEMORY_ATTACH":             {"n"},
	"CONFIG_DEBUG_CREDENTIALS":               {"y"},
	"CONFIG_DEBUG_LIST":                      {"y"},
	"CONFIG_DEBUG_NOTIFIERS":                 {"y"},
	"CONFIG_DEBUG_SG":                        {"y"},
	"CONFIG_DEBUG_VIRTUAL":                   {"y"},
	"CONFIG_DEBUG_WX":                        {"y"},
	"CONFIG_EFI_DISABLE_PCI_DMA":             {"y"},
	"CONFIG_EXT4_FS":                         {"y"},
	"CONFIG_FORTIFY_SOURCE":                  {"y"},
	"CONFIG_GCC_PLUGIN_LATENT_ENTROPY":       {"y"},
	"CONFIG_GCC_PLUGIN_RANDSTRUCT":           {"y"},
	"CONFIG_HARDEN_BRANCH_HISTORY":           {"y"},
	"CONFIG_HARDEN_BRANCH_PREDICTOR":         {"y"},
	"CONFIG_HARDENED_USERCOPY":               {"y"},
	"CONFIG_IKCONFIG":                        {"y"},
	"CONFIG_IKCONFIG_PROC":                   {"y"},
	"CONFIG_INIT_ON_ALLOC_DEFAULT_ON":        {"y"},
	"CONFIG_INIT_ON_FREE_DEFAULT_ON":         {"y"},
	"CONFIG_INIT_STACK_ALL_ZERO":             {"y"},
	"CONFIG_INTEGRITY":                       {"y"},
	"CONFIG_IOMMU_DEFAULT_DMA_STRICT":        {"y"},
	"CONFIG_IOMMU_SUPPORT":                   {"y"},
	"CONFIG_IO_STRICT_DEVMEM":                {"y"},
	"CONFIG_IP6_NF_IPTABLES":                 {"y"},
	"CONFIG_IP_NF_IPTABLES":                  {"y"},
	"CONFIG_KFENCE":                          {"y"},
	"CONFIG_KRETPROBES":                      {"n"},
	"CONFIG_KSTACK_ERASE":                    {"y"},
	"CONFIG_LIST_HARDENED":                   {"y"},
	"CONFIG_MITIGATE_SPECTRE_BRANCH_HISTORY": {"y"},
	"CONFIG_MMC":                             {"y"},
	"CONFIG_MMC_BLOCK":                       {"y"},
	"CONFIG_MODULE_SIG":                      {"y"},
	"CONFIG_MODULE_SIG_ALL":                  {"y"},
	"CONFIG_MODULE_SIG_FORCE":                {"y"},
	"CONFIG_MODULE_SIG_SHA512":               {"y"},
	"CONFIG_NETFILTER":                       {"y"},
	"CONFIG_PAGE_TABLE_CHECK":                {"y"},
	"CONFIG_PAGE_TABLE_CHECK_ENFORCED":       {"y"},
	"CONFIG_PANIC_ON_OOPS":                   {"y"},
	"CONFIG_RANDOM_KMALLOC_CACHES":           {"y"},
	"CONFIG_RANDSTRUCT_FULL":                 {"y"},
	"CONFIG_RANDOMIZE_BASE":                  {"y"},
	"CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT": {"y"},
	"CONFIG_RANDOMIZE_MEMORY":                {"y"},
	"CONFIG_REFCOUNT_FULL":                   {"y"},
	"CONFIG_RESET_ATTACK_MITIGATION":         {"y"},
	"CONFIG_RODATA_FULL_DEFAULT_ENABLED":     {"y"},
	"CONFIG_SCHED_CORE":                      {"y"},
	"CONFIG_SCHED_STACK_END_CHECK":           {"y"},
	"CONFIG_SECCOMP":                         {"y"},
	"CONFIG_SECCOMP_FILTER":                  {"y"},
	"CONFIG_SECURITY":                        {"y"},
	"CONFIG_SECURITY_DMESG_RESTRICT":         {"y"},
	"CONFIG_SECURITY_LANDLOCK":               {"y"},
	"CONFIG_SECURITY_LOCKDOWN_LSM":           {"y"},
	"CONFIG_SECURITY_LOCKDOWN_LSM_EARLY":     {"y"},
	"CONFIG_SECURITY_YAMA":                   {"y"},
	"CONFIG_SHUFFLE_PAGE_ALLOCATOR":          {"y"},
	"CONFIG_SLAB_BUCKETS":                    {"y"},
	"CONFIG_SLAB_FREELIST_HARDENED":          {"y"},
	"CONFIG_SLAB_FREELIST_RANDOM":            {"y"},
	"CONFIG_STACKPROTECTOR":                  {"y"},
	"CONFIG_STACKPROTECTOR_PER_TASK":         {"y"},
	"CONFIG_STACKPROTECTOR_STRONG":           {"y"},
	"CONFIG_STRICT_DEVMEM":                   {"y"},
	"CONFIG_STRICT_KERNEL_RWX":               {"y"},
	"CONFIG_STRICT_MODULE_RWX":               {"y"},
	"CONFIG_SWAP":                            {"y"},
	"CONFIG_SYN_COOKIES":                     {"y"},
	"CONFIG_TMPFS":                           {"y"},
	"CONFIG_UBSAN":                           {"y"},
	"CONFIG_UBSAN_BOUNDS":                    {"y"},
	"CONFIG_UBSAN_TRAP":                      {"y"},
	"CONFIG_UNMAP_KERNEL_AT_EL0":             {"y"},
	"CONFIG_VMAP_STACK":                      {"y"},
	"CONFIG_WERROR":                          {"y"},
	"CONFIG_ZERO_CALL_USED_REGS":             {"y"},

	// Built-in or loadable ("y" | "m") controls.
	"CONFIG_CRYPTO_CCM":    {"y", "m"},
	"CONFIG_CRYPTO_CMAC":   {"y", "m"},
	"CONFIG_CRYPTO_ECDH":   {"y", "m"},
	"CONFIG_CRYPTO_GCM":    {"y", "m"},
	"CONFIG_CRYPTO_SHA256": {"y", "m"},
	"CONFIG_ZRAM":          {"y", "m"},

	// Exact scalar values from upstream hardening.config.
	"CONFIG_ARCH_MMAP_RND_BITS":        {"18"},
	"CONFIG_ARCH_MMAP_RND_COMPAT_BITS": {"11"},
	"CONFIG_DEFAULT_MMAP_MIN_ADDR":     {"32768"},
	"CONFIG_LSM":                       {`"landlock,lockdown,yama,loadpin,safesetid,integrity"`},
	"CONFIG_MMAP_RND_BITS":             {"18"},
	"CONFIG_PANIC_TIMEOUT":             {"10"},

	// Disabled ("n") controls from upstream hardening.config + KSPP reference catalog.
	"CONFIG_ACPI_CUSTOM_METHOD":        {"n"},
	"CONFIG_AIO":                       {"n"},
	"CONFIG_ALLOW_DEV_COREDUMP":        {"n"},
	"CONFIG_ANDROID_BINDER_IPC":        {"n"},
	"CONFIG_BINFMT_MISC":               {"n"},
	"CONFIG_BLK_DEV_FD":                {"n"},
	"CONFIG_BLK_DEV_LOOP":              {"n"},
	"CONFIG_BPF_KPROBE_OVERRIDE":       {"n"},
	"CONFIG_BRCMDBG":                   {"n"},
	"CONFIG_BRCM_TRACING":              {"n"},
	"CONFIG_BT_DEBUGFS":                {"n"},
	"CONFIG_CFG80211_DEBUGFS":          {"n"},
	"CONFIG_CFI_PERMISSIVE":            {"n"},
	"CONFIG_COMPAT":                    {"n"},
	"CONFIG_COMPAT_BRK":                {"n"},
	"CONFIG_COMPAT_VDSO":               {"n"},
	"CONFIG_CRASH_DUMP":                {"n"},
	"CONFIG_DEBUG_FS":                  {"n"},
	"CONFIG_DEBUG_KMEMLEAK":            {"n"},
	"CONFIG_DEVMEM":                    {"n"},
	"CONFIG_DEVKMEM":                   {"n"},
	"CONFIG_DEVPORT":                   {"n"},
	"CONFIG_DEVPTS_MULTIPLE_INSTANCES": {"n"},
	"CONFIG_DRM_LEGACY":                {"n"},
	"CONFIG_FB_DEFERRED_IO":            {"n"},
	"CONFIG_FTRACE":                    {"n"},
	"CONFIG_FW_LOADER_USER_HELPER":     {"n"},
	"CONFIG_HIBERNATION":               {"n"},
	"CONFIG_INET_DIAG":                 {"n"},
	"CONFIG_INPUT_EVBUG":               {"n"},
	"CONFIG_IO_URING":                  {"n"},
	"CONFIG_KALLSYMS_ALL":              {"n"},
	"CONFIG_KEXEC":                     {"n"},
	"CONFIG_KEXEC_CORE":                {"n"},
	"CONFIG_KEXEC_FILE":                {"n"},
	"CONFIG_KGDB":                      {"n"},
	"CONFIG_KPROBES":                   {"n"},
	"CONFIG_LDISC_AUTOLOAD":            {"n"},
	"CONFIG_LEGACY_PTYS":               {"n"},
	"CONFIG_LEGACY_TIOCSTI":            {"n"},
	"CONFIG_LIVEPATCH":                 {"n"},
	"CONFIG_LOCALVERSION_AUTO":         {"n"},
	"CONFIG_MAGIC_SYSRQ":               {"n"},
	"CONFIG_MEMCG_SWAP":                {"n"},
	"CONFIG_MODIFY_LDT_SYSCALL":        {"n"},
	"CONFIG_MODULES":                   {"n"},
	"CONFIG_NFSD":                      {"n"},
	"CONFIG_N_GSM":                     {"n"},
	"CONFIG_OABI_COMPAT":               {"n"},
	"CONFIG_PAGE_OWNER":                {"n"},
	"CONFIG_PROC_KCORE":                {"n"},
	"CONFIG_PROFILING":                 {"n"},
	"CONFIG_PSTORE_BLK":                {"n"},
	"CONFIG_SECURITY_SELINUX_DEVELOP":  {"n"},
	"CONFIG_SLAB_MERGE_DEFAULT":        {"n"},
	"CONFIG_STAGING":                   {"n"},
	"CONFIG_SYSFS_SYSCALL":             {"n"},
	"CONFIG_TRIM_UNUSED_KSYMS":         {"y"},
	"CONFIG_UBSAN_ALIGNMENT":           {"n"},
	"CONFIG_UBSAN_BOOL":                {"n"},
	"CONFIG_UBSAN_DIV_ZERO":            {"n"},
	"CONFIG_UBSAN_ENUM":                {"n"},
	"CONFIG_UBSAN_INTEGER_WRAP":        {"n"},
	"CONFIG_UBSAN_SHIFT":               {"n"},
	"CONFIG_UBSAN_UNREACHABLE":         {"n"},
	"CONFIG_UPROBES":                   {"n"},
	"CONFIG_USELIB":                    {"n"},
	"CONFIG_USERFAULTFD":               {"n"},
	"CONFIG_USER_NS":                   {"n"},
	"CONFIG_X86_PTDUMP":                {"n"},
	"CONFIG_ZSMALLOC_STAT":             {"n"},
	"CONFIG_ZRAM_WRITEBACK":            {"n"},
}

// DesiredForExpectedSymbol returns the desired Kconfig value(s) for sym in an expected_results
// baseline, matching tools/linux/mainline/hardening_report.py.
func DesiredForExpectedSymbol(sym string) []string {
	if vals, ok := referenceDesired[sym]; ok {
		return append([]string(nil), vals...)
	}
	for _, suf := range []string{"DBG", "DEBUG", "DEBUGFS", "TRACING", "DEVPORT", "CRASH_DUMP", "USER_NS", "FW_LOADER_USER_HELPER"} {
		if strings.HasSuffix(sym, suf) {
			return []string{"n"}
		}
	}
	return []string{"y"}
}

// DefaultMainlineBaseline returns the shared mainline 6.18 hardening and eMMC Kconfig baseline
// used when --require-mainline is active without a board-specific baseline JSON on disk.
func DefaultMainlineBaseline() Baseline {
	enabled := map[string][]string{
		"CONFIG_IKCONFIG":                        {"y"},
		"CONFIG_IKCONFIG_PROC":                   {"y"},
		"CONFIG_BUG":                             {"y"},
		"CONFIG_STRICT_KERNEL_RWX":               {"y"},
		"CONFIG_STRICT_MODULE_RWX":               {"y"},
		"CONFIG_STACKPROTECTOR":                  {"y"},
		"CONFIG_STACKPROTECTOR_STRONG":           {"y"},
		"CONFIG_HARDENED_USERCOPY":               {"y"},
		"CONFIG_FORTIFY_SOURCE":                  {"y"},
		"CONFIG_SLAB_FREELIST_RANDOM":            {"y"},
		"CONFIG_SLAB_FREELIST_HARDENED":          {"y"},
		"CONFIG_LIST_HARDENED":                   {"y"},
		"CONFIG_INIT_ON_ALLOC_DEFAULT_ON":        {"y"},
		"CONFIG_INIT_ON_FREE_DEFAULT_ON":         {"y"},
		"CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT": {"y"},
		"CONFIG_STRICT_DEVMEM":                   {"y"},
		"CONFIG_SECCOMP":                         {"y"},
		"CONFIG_SECCOMP_FILTER":                  {"y"},
		"CONFIG_SYN_COOKIES":                     {"y"},
		"CONFIG_SECURITY":                        {"y"},
		"CONFIG_SECURITY_DMESG_RESTRICT":         {"y"},
		"CONFIG_BPF_UNPRIV_DEFAULT_OFF":          {"y"},
		"CONFIG_EXT4_FS":                         {"y"},
		"CONFIG_TMPFS":                           {"y"},
		"CONFIG_SWAP":                            {"y"},
		"CONFIG_ZRAM":                            {"y", "m"},
		"CONFIG_BLOCK":                           {"y"},
		"CONFIG_MMC":                             {"y"},
		"CONFIG_MMC_BLOCK":                       {"y"},
	}
	disabled := []string{
		"CONFIG_DEBUG_FS",
		"CONFIG_CFG80211_DEBUGFS",
		"CONFIG_USERFAULTFD",
		"CONFIG_LEGACY_TIOCSTI",
		"CONFIG_LDISC_AUTOLOAD",
		"CONFIG_LEGACY_PTYS",
		"CONFIG_COMPAT_BRK",
		"CONFIG_PROC_KCORE",
		"CONFIG_DEVKMEM",
		"CONFIG_KGDB",
		"CONFIG_KEXEC",
		"CONFIG_KEXEC_FILE",
		"CONFIG_HIBERNATION",
		"CONFIG_MAGIC_SYSRQ",
		"CONFIG_KALLSYMS_ALL",
		"CONFIG_ZRAM_WRITEBACK",
		"CONFIG_PSTORE_BLK",
		"CONFIG_LOCALVERSION_AUTO",
	}
	return Baseline{
		Board:                "common-mainline",
		SoC:                  "generic",
		KernelSeries:         "6.18",
		RequiredEnabled:      enabled,
		RequiredValues:       map[string]string{},
		RequiredDisabled:     disabled,
		DocumentedExceptions: map[string]Exception{},
	}
}

// LoadBaseline reads and normalizes a per-board hardening baseline JSON file.
func LoadBaseline(path string) (Baseline, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Baseline{}, err
	}
	return ParseBaseline(b)
}

// ParseBaseline parses a baseline JSON payload in either required_enabled/required_disabled or
// expected_results/waivers format.
func ParseBaseline(data []byte) (Baseline, error) {
	var raw rawBaselineFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return Baseline{}, err
	}
	out := Baseline{
		Board:                raw.Board,
		SoC:                  raw.SoC,
		Arch:                 raw.Arch,
		KernelSeries:         raw.KernelSeries,
		RequiredEnabled:      map[string][]string{},
		RequiredValues:       map[string]string{},
		DocumentedExceptions: map[string]Exception{},
	}
	for k, v := range raw.RequiredValues {
		out.RequiredValues[k] = v
	}
	for k, v := range raw.DocumentedExceptions {
		out.DocumentedExceptions[k] = v
	}
	if len(raw.RequiredEnabled) > 0 || len(raw.RequiredDisabled) > 0 || len(raw.RequiredValues) > 0 {
		for sym, val := range raw.RequiredEnabled {
			switch typed := val.(type) {
			case string:
				out.RequiredEnabled[sym] = []string{typed}
			case []any:
				var list []string
				for _, elem := range typed {
					s, ok := elem.(string)
					if !ok {
						return Baseline{}, fmt.Errorf("required_enabled[%s]: non-string element", sym)
					}
					list = append(list, s)
				}
				if len(list) == 0 {
					return Baseline{}, fmt.Errorf("required_enabled[%s]: empty list", sym)
				}
				out.RequiredEnabled[sym] = list
			default:
				return Baseline{}, fmt.Errorf("required_enabled[%s]: unsupported value type", sym)
			}
		}
		out.RequiredDisabled = append(out.RequiredDisabled, raw.RequiredDisabled...)
		return out, nil
	}

	if len(raw.ExpectedResults) > 0 {
		for sym, rawVerdict := range raw.ExpectedResults {
			verdict, explicitVal, hasExplicit := strings.Cut(strings.TrimSpace(rawVerdict), ":")
			wantList := DesiredForExpectedSymbol(sym)
			switch verdict {
			case "PASS":
				if hasExplicit && explicitVal != "" {
					wantList = []string{explicitVal}
				}
				if len(wantList) == 1 && wantList[0] == "n" {
					out.RequiredDisabled = append(out.RequiredDisabled, sym)
				} else if len(wantList) == 1 && wantList[0] != "y" && wantList[0] != "m" {
					out.RequiredValues[sym] = wantList[0]
				} else {
					out.RequiredEnabled[sym] = wantList
				}
			case "WAIVED":
				reason := strings.TrimSpace(raw.Waivers[sym])
				upWant := wantList[0]
				actual := "n"
				if hasExplicit && explicitVal != "" {
					actual = explicitVal
				} else if upWant == "n" {
					actual = "y"
				}
				out.DocumentedExceptions[sym] = Exception{
					Actual:            actual,
					UpstreamHardening: upWant,
					Reason:            reason,
				}
			default:
				return Baseline{}, fmt.Errorf("expected_results[%s]: unsupported verdict %q", sym, rawVerdict)
			}
		}
		for sym, reason := range raw.ArchNotApplicable {
			if _, exists := out.DocumentedExceptions[sym]; !exists {
				wantList := DesiredForExpectedSymbol(sym)
				out.DocumentedExceptions[sym] = Exception{
					Actual:            "n",
					UpstreamHardening: wantList[0],
					Reason:            strings.TrimSpace(reason),
				}
			}
		}
		sort.Strings(out.RequiredDisabled)
		return out, nil
	}

	return Baseline{}, errors.New("baseline JSON carries neither required_enabled nor expected_results")
}

// ParseKernelConfig parses Kconfig text into a map of CONFIG_* -> value ("y", "m", "n", ...).
func ParseKernelConfig(text string) map[string]string {
	cfg := make(map[string]string, 512)
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "CONFIG_") {
			if k, v, ok := strings.Cut(line, "="); ok && k != "" && v != "" {
				cfg[k] = v
			}
			continue
		}
		if strings.HasPrefix(line, "# CONFIG_") && strings.HasSuffix(line, " is not set") {
			sym := strings.TrimSuffix(strings.TrimPrefix(line, "# "), " is not set")
			sym = strings.TrimSpace(sym)
			if strings.HasPrefix(sym, "CONFIG_") {
				cfg[sym] = "n"
			}
		}
	}
	return cfg
}

// defaultMainlineBaselineForBoard adjusts DefaultMainlineBaseline for raw-NAND UBI boards
// (brownie, churro, crumpet) where storage is MTD/UBI/UBIFS rather than eMMC/ext4.
func defaultMainlineBaselineForBoard(board string) Baseline {
	bl := DefaultMainlineBaseline()
	if isRawNANDUBIBoard(board) {
		delete(bl.RequiredEnabled, "CONFIG_EXT4_FS")
		delete(bl.RequiredEnabled, "CONFIG_MMC_BLOCK")
		bl.RequiredEnabled["CONFIG_MTD_UBI"] = []string{"y"}
		bl.RequiredEnabled["CONFIG_UBIFS_FS"] = []string{"y"}
	}
	return bl
}

// CheckConfigAgainstBaseline returns every regression in cfg relative to b.
func CheckConfigAgainstBaseline(cfg map[string]string, b Baseline) []string {
	var fails []string

	enKeys := make([]string, 0, len(b.RequiredEnabled))
	for sym := range b.RequiredEnabled {
		enKeys = append(enKeys, sym)
	}
	sort.Strings(enKeys)
	for _, sym := range enKeys {
		allowed := b.RequiredEnabled[sym]
		got := cfg[sym]
		if got == "" {
			got = "n"
		}
		matched := false
		for _, w := range allowed {
			if got == w {
				matched = true
				break
			}
			// CONFIG_CRYPTO_SHA256 in Linux 6.18 can be satisfied by CONFIG_CRYPTO_LIB_SHA256=y|m.
			if sym == "CONFIG_CRYPTO_SHA256" && (w == "y" || w == "m") {
				if lib := cfg["CONFIG_CRYPTO_LIB_SHA256"]; lib == "y" || lib == "m" {
					matched = true
					break
				}
			}
			// Monolithic kernels with CONFIG_MODULES unset have no loadable modules; STRICT_KERNEL_RWX covers all code.
			if sym == "CONFIG_STRICT_MODULE_RWX" && w == "y" &&
				cfg["CONFIG_MODULES"] != "y" && cfg["CONFIG_STRICT_KERNEL_RWX"] == "y" {
				matched = true
				break
			}
			// Kernels with CONFIG_BPF_SYSCALL unset expose no unprivileged BPF syscall.
			if sym == "CONFIG_BPF_UNPRIV_DEFAULT_OFF" && w == "y" && cfg["CONFIG_BPF_SYSCALL"] != "y" {
				matched = true
				break
			}
		}
		if !matched {
			fails = append(fails, fmt.Sprintf("%s=%s (want %s)", sym, got, strings.Join(allowed, "|")))
		}
	}

	valKeys := make([]string, 0, len(b.RequiredValues))
	for sym := range b.RequiredValues {
		valKeys = append(valKeys, sym)
	}
	sort.Strings(valKeys)
	for _, sym := range valKeys {
		want := b.RequiredValues[sym]
		got := cfg[sym]
		if got == "" {
			got = "n"
		}
		if got != want {
			fails = append(fails, fmt.Sprintf("%s=%s (want %s)", sym, got, want))
		}
	}

	disKeys := append([]string(nil), b.RequiredDisabled...)
	sort.Strings(disKeys)
	for _, sym := range disKeys {
		got := cfg[sym]
		if got == "" {
			got = "n"
		}
		if got != "n" {
			fails = append(fails, fmt.Sprintf("%s=%s (must be disabled)", sym, got))
		}
	}

	excKeys := make([]string, 0, len(b.DocumentedExceptions))
	for sym := range b.DocumentedExceptions {
		excKeys = append(excKeys, sym)
	}
	sort.Strings(excKeys)
	for _, sym := range excKeys {
		exc := b.DocumentedExceptions[sym]
		if strings.TrimSpace(exc.Reason) == "" {
			fails = append(fails, fmt.Sprintf("%s exception has empty reason", sym))
			continue
		}
		got := cfg[sym]
		if got == "" {
			got = "n"
		}
		// Allow either the documented board value or an improvement to upstream_hardening.
		if got != exc.Actual && (exc.UpstreamHardening == "" || got != exc.UpstreamHardening) {
			fails = append(fails, fmt.Sprintf("%s=%s (exception expects %s)", sym, got, exc.Actual))
		}
	}

	return fails
}
