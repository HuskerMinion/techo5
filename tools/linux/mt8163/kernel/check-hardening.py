#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check an MT8163 kernel .config against TECHO5's hardening and eMMC baseline.

    check-hardening.py [--baseline hardening-baseline-rook.json]
                       [--report hardening-report-rook.txt]
                       kernel.config

Reference list: Linux kernel/configs/hardening.config, a13xp0p0v's
kernel-hardening-checker (KSPP), and TECHO5 mainline Rules 10, 11, and 12.
Fails (exit 1) on any regression against the recorded board baseline or any
unrecorded failure, and writes a deterministic per-board report file suitable
for inclusion in SHA256SUMS.
"""
import argparse
import hashlib
import json
import os
import sys

# (symbol, category, desired_value, description)
# desired_value is either "y" or "is not set".
CHECKS = [
    # 1. Provability, build discipline, and hardware watchdog continuity (Rules 10 & 11)
    ("CONFIG_IKCONFIG", "provability", "y", "Embed .config in kernel image"),
    ("CONFIG_IKCONFIG_PROC", "provability", "y", "Expose /proc/config.gz for live hash check"),
    ("CONFIG_WERROR", "provability", "y", "Compile kernel with -Werror"),
    ("CONFIG_WATCHDOG_HANDLE_BOOT_ENABLED", "watchdog_safety", "y", "Keep boot-armed TOPRGU WDT active until userspace opens /dev/watchdog"),
    ("CONFIG_MEDIATEK_WATCHDOG", "watchdog_safety", "y", "Built-in MediaTek TOPRGU hardware watchdog"),

    # 2. Memory permissions, ARMv8.0 PAN/KPTI, and stack/control-flow protection (hardening.config / KSPP)
    ("CONFIG_BUG", "self_protection", "y", "Keep BUG() reporting active"),
    ("CONFIG_STRICT_KERNEL_RWX", "self_protection", "y", "Strict W^X on kernel text/rodata"),
    ("CONFIG_VMAP_STACK", "self_protection", "y", "Virtually mapped kernel stacks with guard pages"),
    ("CONFIG_UNMAP_KERNEL_AT_EL0", "self_protection", "y", "Unmap kernel at EL0 (KPTI)"),
    ("CONFIG_ARM64_SW_TTBR0_PAN", "self_protection", "y", "Software TTBR0 Privileged Access Never on ARMv8.0 Cortex-A53"),
    ("CONFIG_STACKPROTECTOR", "self_protection", "y", "Stack canary support"),
    ("CONFIG_STACKPROTECTOR_STRONG", "self_protection", "y", "-fstack-protector-strong"),
    ("CONFIG_RANDOMIZE_BASE", "self_protection", "y", "KASLR support compiled in"),
    ("CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT", "self_protection", "y", "Randomize syscall stack offset"),
    ("CONFIG_PAGE_TABLE_CHECK", "self_protection", "y", "Validate user page-table mappings"),
    ("CONFIG_PAGE_TABLE_CHECK_ENFORCED", "self_protection", "y", "Enforce page-table check"),
    ("CONFIG_IOMMU_SUPPORT", "self_protection", "y", "IOMMU subsystem enabled"),
    ("CONFIG_IOMMU_DEFAULT_DMA_STRICT", "self_protection", "y", "Strict IOMMU TLB invalidation"),
    ("CONFIG_CFI", "self_protection", "y", "Kernel Control Flow Integrity (Clang)"),

    # 3. Allocator, heap, stack, and register initialization (hardening.config / KSPP)
    ("CONFIG_SLAB_FREELIST_RANDOM", "allocator", "y", "Randomize slab freelist order"),
    ("CONFIG_SLAB_FREELIST_HARDENED", "allocator", "y", "Harden slab freelist metadata"),
    ("CONFIG_SLAB_BUCKETS", "allocator", "y", "Dedicated kmalloc buckets for usercopy"),
    ("CONFIG_SHUFFLE_PAGE_ALLOCATOR", "allocator", "y", "Page allocator freelist randomization"),
    ("CONFIG_RANDOM_KMALLOC_CACHES", "allocator", "y", "Multiple randomized kmalloc caches"),
    ("CONFIG_INIT_ON_ALLOC_DEFAULT_ON", "memory_init", "y", "Zero heap/page allocations by default"),
    ("CONFIG_INIT_ON_FREE_DEFAULT_ON", "memory_init", "y", "Zero heap/page memory on free"),
    ("CONFIG_INIT_STACK_ALL_ZERO", "memory_init", "y", "Zero-initialize all stack variables"),
    ("CONFIG_ZERO_CALL_USED_REGS", "memory_init", "y", "Zero caller-used registers on return"),
    ("CONFIG_KSTACK_ERASE", "memory_init", "y", "Erase kernel stack on syscall exit"),

    # 4. Bounds and data-structure integrity checking (hardening.config / KSPP)
    ("CONFIG_HARDENED_USERCOPY", "bounds", "y", "Bounds-check copy_to/from_user"),
    ("CONFIG_FORTIFY_SOURCE", "bounds", "y", "Fortify string/memory helpers"),
    ("CONFIG_UBSAN", "bounds", "y", "Undefined behavior sanitizer core"),
    ("CONFIG_UBSAN_BOUNDS", "bounds", "y", "Array index bounds checking"),
    ("CONFIG_UBSAN_TRAP", "bounds", "y", "Trap immediately on UBSAN violation"),
    ("CONFIG_KFENCE", "bounds", "y", "Sampling heap OOB/UAF detector"),
    ("CONFIG_LIST_HARDENED", "bounds", "y", "Linked-list pointer integrity checks"),
    ("CONFIG_BUG_ON_DATA_CORRUPTION", "bounds", "y", "BUG() on corrupted kernel structures"),

    # 5. Access control and attack-surface reduction (Rule 11 / KSPP)
    ("CONFIG_SECURITY", "access_control", "y", "Linux Security Module framework"),
    ("CONFIG_SECURITY_YAMA", "access_control", "y", "Yama ptrace scope restriction"),
    ("CONFIG_SECURITY_DMESG_RESTRICT", "access_control", "y", "Restrict unprivileged dmesg access"),
    ("CONFIG_PROC_MEM_NO_FORCE", "access_control", "y", "Never allow /proc/pid/mem RO write override"),
    ("CONFIG_SECCOMP", "access_control", "y", "Seccomp syscall filtering"),
    ("CONFIG_SECCOMP_FILTER", "access_control", "y", "Seccomp BPF syscall filter"),
    ("CONFIG_SYN_COOKIES", "network", "y", "TCP SYN cookie flood protection"),
    ("CONFIG_BPF_UNPRIV_DEFAULT_OFF", "attack_surface", "y", "Disable unprivileged BPF by default"),
    ("CONFIG_BPF_JIT_ALWAYS_ON", "attack_surface", "y", "Remove eBPF interpreter (JIT only)"),
    ("CONFIG_MODULES", "attack_surface", "is not set", "Disable loadable kernel modules completely"),
    ("CONFIG_DEVMEM", "attack_surface", "is not set", "Disable /dev/mem physical memory device completely"),
    ("CONFIG_DEVPORT", "attack_surface", "is not set", "No /dev/port device"),
    ("CONFIG_PROC_KCORE", "attack_surface", "is not set", "No /proc/kcore kernel core view"),
    ("CONFIG_IO_URING", "attack_surface", "is not set", "Disable io_uring syscall attack surface"),
    ("CONFIG_USERFAULTFD", "attack_surface", "is not set", "Disable userfaultfd() syscall"),
    ("CONFIG_USER_NS", "attack_surface", "is not set", "Disable unprivileged user namespaces"),
    ("CONFIG_LEGACY_TIOCSTI", "attack_surface", "is not set", "Disable legacy TIOCSTI TTY injection"),
    ("CONFIG_LDISC_AUTOLOAD", "attack_surface", "is not set", "Do not autoload TTY line disciplines"),
    ("CONFIG_LEGACY_PTYS", "attack_surface", "is not set", "Disable legacy BSD PTYs"),
    ("CONFIG_COMPAT_BRK", "attack_surface", "is not set", "Keep userspace brk ASLR active"),
    ("CONFIG_COMPAT_VDSO", "attack_surface", "is not set", "Keep userspace VDSO ASLR active"),
    ("CONFIG_COMPAT", "attack_surface", "is not set", "32-bit compat syscall ABI"),
    ("CONFIG_FW_LOADER_USER_HELPER", "attack_surface", "is not set", "No userspace firmware helper"),
    ("CONFIG_KALLSYMS_ALL", "attack_surface", "is not set", "Do not expose data symbols in kallsyms"),

    # 6. No debug backdoors or vendor debug knobs in release kernel (Rule 11)
    ("CONFIG_DEBUG_FS", "no_debug", "is not set", "debugfs disabled in release kernel"),
    ("CONFIG_KGDB", "no_debug", "is not set", "KGDB kernel debugger disabled"),
    ("CONFIG_MAGIC_SYSRQ", "no_debug", "is not set", "Magic SysRq disabled"),
    ("CONFIG_KEXEC", "no_debug", "is not set", "kexec system call disabled"),
    ("CONFIG_KEXEC_FILE", "no_debug", "is not set", "kexec_file_load disabled"),
    ("CONFIG_CRASH_DUMP", "no_debug", "is not set", "kdump crash kernel disabled"),
    ("CONFIG_HIBERNATION", "no_debug", "is not set", "Hibernation swap image disabled"),
    ("CONFIG_BRCMDBG", "no_debug", "is not set", "Broadcom Wi-Fi debug hooks disabled"),
    ("CONFIG_BRCM_TRACING", "no_debug", "is not set", "Broadcom Wi-Fi ftrace hooks disabled"),
    ("CONFIG_VIDEO_ADV_DEBUG", "no_debug", "is not set", "V4L2 direct register access disabled"),
    ("CONFIG_CFG80211_DEBUGFS", "no_debug", "is not set", "cfg80211 debugfs knobs disabled"),

    # 7. WPA2/WPA3-SAE/PMF crypto and firewall readiness (Rule 11)
    ("CONFIG_CRYPTO_AES", "wifi_security", "y", "AES cipher for WPA2/WPA3"),
    ("CONFIG_CRYPTO_CCM", "wifi_security", "y", "CCM mode for WPA2-CCMP"),
    ("CONFIG_CRYPTO_GCM", "wifi_security", "y", "GCM mode for WPA3-GCMP"),
    ("CONFIG_CRYPTO_CMAC", "wifi_security", "y", "AES-CMAC for 802.11w PMF (BIP)"),
    ("CONFIG_CRYPTO_SHA256", "wifi_security", "y", "SHA-256 for WPA2/WPA3-SAE/PMF"),
    ("CONFIG_CRYPTO_SHA512", "wifi_security", "y", "SHA-384/SHA-512 for WPA3-SAE Suite-B"),
    ("CONFIG_CRYPTO_ECDH", "wifi_security", "y", "ECC primitives for WPA3-SAE"),
    ("CONFIG_CRYPTO_HMAC", "wifi_security", "y", "HMAC for WPA2/WPA3 key derivation"),

    # 8. eMMC wear-protection invariants (Rule 12)
    ("CONFIG_ZRAM", "emmc_protection", "y", "Swap in RAM via zram only (never flash)"),
    ("CONFIG_TMPFS", "emmc_protection", "y", "tmpfs for /run, /tmp, /var/log, /var/tmp, /dev/shm"),
    ("CONFIG_SQUASHFS", "emmc_protection", "y", "Read-only squashfs slot root support"),
    ("CONFIG_EXT4_FS", "emmc_protection", "y", "ext4 with noatime and commit=60 support"),
    ("CONFIG_MMC_BLOCK", "emmc_protection", "y", "mmcblk0 stat sectors for flash-writes sensor"),
    ("CONFIG_PSTORE_RAM", "emmc_protection", "y", "Crash logs stored in RAM (ramoops), not flash"),
    ("CONFIG_PSTORE_BLK", "emmc_protection", "is not set", "Never write pstore crash logs to eMMC block dev"),
]

DEFAULT_BASELINE = os.path.join(
    os.path.dirname(os.path.abspath(__file__)),
    "hardening-baseline-rook.json",
)


def parse_config(cfg_bytes):
    """Parse kernel .config bytes into {CONFIG_FOO: 'y'|'m'|'"..."'|...}."""
    vals = {}
    text = cfg_bytes.decode("utf-8", errors="replace")
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if "=" in line:
            k, v = line.split("=", 1)
            if k.startswith("CONFIG_"):
                vals[k] = v
    return vals


def load_baseline(path=DEFAULT_BASELINE):
    with open(path, "r", encoding="utf-8") as f:
        return json.load(f)


def evaluate(cfg_bytes, baseline=None):
    """Evaluate cfg_bytes against CHECKS and baseline dict.

    Returns (errors, rows, report_text).
    """
    if baseline is None:
        baseline = load_baseline()
    expected_map = baseline.get("expected_results", {})
    waivers = baseline.get("waivers", {})
    vals = parse_config(cfg_bytes)
    cfg_sha256 = hashlib.sha256(cfg_bytes).hexdigest()

    errors = []
    rows = []
    counts = {"PASS": 0, "WAIVED": 0, "FAIL": 0}

    seen_syms = set()
    for sym, cat, desired, desc in CHECKS:
        if sym == "CONFIG_VIDEO_ADV_DEBUG" and baseline.get("board") != "rook":
            continue
        seen_syms.add(sym)
        actual = vals.get(sym, "is not set")
        matched = (actual == desired)
        rec = expected_map.get(sym)
        note = desc

        if rec is None:
            status = "FAIL"
            errors.append("%s missing from baseline expected_results" % sym)
        elif matched:
            status = "PASS"
            if rec == "WAIVED":
                note = "%s (improved over WAIVED baseline)" % desc
        else:
            if rec == "WAIVED" and sym in waivers:
                status = "WAIVED"
                note = waivers[sym]
            else:
                status = "FAIL"
                errors.append(
                    "hardening regression on %s: desired %r, got %r (baseline %s)"
                    % (sym, desired, actual, rec)
                )

        counts[status] += 1
        rows.append((cat, sym, desired, actual, status, note))

    for sym in sorted(set(expected_map) - seen_syms):
        errors.append("stale symbol in baseline expected_results: %s" % sym)

    lines = [
        "# TECHO5 Kernel Hardening & eMMC Protection Report",
        "board: %s" % baseline.get("board", "rook"),
        "soc: %s" % baseline.get("soc", "mt8163"),
        "arch: %s" % baseline.get("arch", "arm64"),
        "kernel_series: %s" % baseline.get("kernel_series", "6.18"),
        "config_sha256: %s" % cfg_sha256,
        "summary: PASS=%d WAIVED=%d FAIL=%d TOTAL=%d"
        % (counts["PASS"], counts["WAIVED"], counts["FAIL"], len(rows)),
        "overall: %s" % ("FAIL" if errors else "PASS"),
        "",
        "%-16s %-38s %-12s %-12s %-8s %s"
        % ("CATEGORY", "OPTION", "DESIRED", "ACTUAL", "STATUS", "DETAIL"),
        "-" * 132,
    ]
    for cat, sym, desired, actual, status, note in rows:
        lines.append(
            "%-16s %-38s %-12s %-12s %-8s %s"
            % (cat, sym, desired, actual, status, note)
        )

    waived_rows = [r for r in rows if r[4] == "WAIVED"]
    if waived_rows:
        lines.append("")
        lines.append("# Documented Board / Toolchain Waivers")
        for _, sym, desired, actual, _, reason in waived_rows:
            lines.append("- %s (desired=%s, actual=%s): %s" % (sym, desired, actual, reason))

    arch_na = baseline.get("arch_not_applicable", {})
    if arch_na:
        lines.append("")
        lines.append("# kernel/configs/hardening.config Options Not Applicable on This Board")
        for sym, reason in sorted(arch_na.items()):
            lines.append("- %s: %s" % (sym, reason))

    if errors:
        lines.append("")
        lines.append("# Failures")
        for err in errors:
            lines.append("- %s" % err)

    report_text = "\n".join(lines) + "\n"
    return errors, rows, report_text


def main(argv):
    ap = argparse.ArgumentParser(description="Check kernel .config against TECHO5 hardening baseline.")
    ap.add_argument(
        "--baseline",
        default=DEFAULT_BASELINE,
        help="recorded board baseline JSON (default: %s)" % os.path.basename(DEFAULT_BASELINE),
    )
    ap.add_argument("--report", default=None, help="write deterministic hardening report to PATH")
    ap.add_argument("config", help="built kernel .config file")
    args = ap.parse_args(argv[1:])

    with open(args.config, "rb") as f:
        cfg_bytes = f.read()
    baseline = load_baseline(args.baseline)
    errors, rows, report_text = evaluate(cfg_bytes, baseline)

    if args.report:
        with open(args.report, "w", encoding="utf-8", newline="\n") as f:
            f.write(report_text)

    for e in errors:
        print("FAIL:", e, file=sys.stderr)
    if errors:
        return 1

    pass_n = sum(1 for r in rows if r[4] == "PASS")
    waived_n = sum(1 for r in rows if r[4] == "WAIVED")
    print(
        "OK: %s passed hardening baseline (%d PASS, %d WAIVED, 0 FAIL)"
        % (args.config, pass_n, waived_n)
    )
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
