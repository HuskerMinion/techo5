#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Generate a deterministic per-board kernel hardening and eMMC-protection report.

Compares a built kernel configuration (.config, /proc/config.gz, or embedded
CONFIG_IKCONFIG extracted directly from boot-<board>.img) against:
  1. Upstream Linux kernel/configs/hardening.config (pinned 6.18 copy by default,
     or --upstream-hardening PATH from the unpacked kernel tree).
  2. Reference kernel-hardening-checker (a13xp0p0v / KSPP) controls for arm64 and
     32-bit arm, combined with TECHO5 mainline security and eMMC controls
     (docs/security.md and docs/mainline-plan.md Rule 8).
  3. The recorded per-board baseline JSON (--baseline), computing the baseline diff
     (regressions, improvements, documented exceptions/waivers) and failing (exit 1)
     on any regression or undocumented upstream hardening.config delta. By default,
     when a previously waived option is tightened to match upstream hardening.config,
     the report marks it IMPROVED (pass --fail-on-stale-waivers to fail like
     check_hardening.py's in-tree build gate).

Output contains no timestamps, build-host paths, or usernames, so CI and local
release builds produce a byte-identical report suitable for SHA256SUMS and
Sigstore build-provenance attestation (actions/attest-build-provenance).

Usage:
    hardening_report.py --baseline hardening-baseline-common.json \
                        [--upstream-hardening kernel/configs/hardening.config] \
                        [--readme README.md | --no-readme-check] \
                        [--release-version v1.6.73] \
                        [--output techo5-hardening-donut-v1.6.73.txt] \
                        [--json techo5-hardening-donut-v1.6.73.json] \
                        [--sha256sums SHA256SUMS] \
                        <kernel.config | config.gz | boot-board.img>
"""
import argparse
import hashlib
import json
import os
import struct
import sys
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

import bootimg  # noqa: E402
import check_hardening  # noqa: E402
import check_source  # noqa: E402

REPORT_FORMAT = "techo5-hardening-report/v1"
MAX_CONFIG_BYTES = 8 << 20

# Reference catalog modeled on a13xp0p0v/kernel-hardening-checker (KSPP / CLIP OS)
# plus TECHO5 mainline security and eMMC-wear controls (docs/security.md, docs/mainline-plan.md).
# Tuple: (symbol, category, desired, arch_scope, source, description)
#   desired: "y", "n", or tuple of accepted values e.g. ("y", "m")
#   arch_scope: "all", "arm64", or "arm"
REFERENCE_CHECKS = [
    # 1. Provability (docs/security.md; note KSPP suggests IKCONFIG_PROC=n for info hiding,
    #    whereas TECHO5 keeps IKCONFIG_PROC=y so running units are provable via security-check)
    ("CONFIG_IKCONFIG", "provability", "y", "all", "TECHO5-security",
     "Embed .config in kernel image for check_source.py verification"),
    ("CONFIG_IKCONFIG_PROC", "provability", "y", "all", "TECHO5-security",
     "Expose /proc/config.gz (0444) for on-device echod security-check"),
    ("CONFIG_LOCALVERSION_AUTO", "provability", "n", "all", "TECHO5-security",
     "Deterministic release string for reproducible tarball rebuilds"),

    # 2. Memory permissions, stack, and control-flow self-protection (KSPP + hardening.config)
    ("CONFIG_BUG", "self_protection", "y", "all", "KSPP/hardening.config",
     "Keep BUG() traps active on kernel invariant failures"),
    ("CONFIG_STRICT_KERNEL_RWX", "self_protection", "y", "all", "KSPP/hardening.config",
     "Enforce strict W^X page permissions on kernel text and rodata"),
    ("CONFIG_STRICT_MODULE_RWX", "self_protection", "y", "all", "KSPP/hardening.config",
     "Enforce strict W^X page permissions on loadable modules"),
    ("CONFIG_VMAP_STACK", "self_protection", "y", "arm64", "KSPP/hardening.config",
     "Virtually mapped kernel stacks with guard pages"),
    ("CONFIG_STACKPROTECTOR", "self_protection", "y", "all", "KSPP/hardening.config",
     "Enable stack canary support"),
    ("CONFIG_STACKPROTECTOR_STRONG", "self_protection", "y", "all", "KSPP/hardening.config",
     "Enable -fstack-protector-strong across kernel and out-of-tree modules"),
    ("CONFIG_RANDOMIZE_BASE", "self_protection", "y", "arm64", "KSPP/hardening.config",
     "Kernel Address Space Layout Randomization (KASLR)"),
    ("CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT", "self_protection", "y", "all", "KSPP/hardening.config",
     "Randomize kernel stack offset on every syscall entry"),
    ("CONFIG_PAGE_TABLE_CHECK", "self_protection", "y", "arm64", "KSPP/hardening.config",
     "Validate userspace page-table mapping invariants"),
    ("CONFIG_PAGE_TABLE_CHECK_ENFORCED", "self_protection", "y", "arm64", "KSPP/hardening.config",
     "Halt immediately on invalid page-table sharing"),
    ("CONFIG_IOMMU_SUPPORT", "self_protection", "y", "all", "KSPP/hardening.config",
     "Enable IOMMU DMA isolation subsystem"),
    ("CONFIG_IOMMU_DEFAULT_DMA_STRICT", "self_protection", "y", "all", "KSPP/hardening.config",
     "Synchronous IOMMU TLB invalidation on unmap"),
    ("CONFIG_CFI", "self_protection", "y", "arm64", "KSPP/hardening.config",
     "Clang Kernel Control Flow Integrity (kCFI)"),

    # 3. Architecture-specific CPU mitigations (KSPP arm64 / arm)
    ("CONFIG_UNMAP_KERNEL_AT_EL0", "arch_hardening", "y", "arm64", "KSPP",
     "KPTI page-table isolation against Meltdown-class attacks"),
    ("CONFIG_ARM64_SW_TTBR0_PAN", "arch_hardening", "y", "arm64", "KSPP",
     "Emulated Privileged Access Never on ARMv8.0 cores"),
    ("CONFIG_ARM64_PTR_AUTH", "arch_hardening", "y", "arm64", "KSPP",
     "ARM64 Pointer Authentication support"),
    ("CONFIG_ARM64_PTR_AUTH_KERNEL", "arch_hardening", "y", "arm64", "KSPP",
     "Compile kernel with Pointer Authentication instructions"),
    ("CONFIG_ARM64_BTI", "arch_hardening", "y", "arm64", "KSPP",
     "ARM64 Branch Target Identification support"),
    ("CONFIG_ARM64_E0PD", "arch_hardening", "y", "arm64", "KSPP",
     "EL0 fault timing protection on kernel addresses"),
    ("CONFIG_MITIGATE_SPECTRE_BRANCH_HISTORY", "arch_hardening", "y", "arm64", "KSPP",
     "Mitigate Spectre-BHB branch history injection"),
    ("CONFIG_CPU_SW_DOMAIN_PAN", "arch_hardening", "y", "arm", "KSPP",
     "ARMv7 domain-based Privileged Access Never"),
    ("CONFIG_HARDEN_BRANCH_PREDICTOR", "arch_hardening", "y", "arm", "KSPP",
     "Harden ARMv7 branch predictor across context switches"),

    # 4. Slab and page allocator hardening (KSPP + hardening.config)
    ("CONFIG_SLAB_FREELIST_RANDOM", "allocator", "y", "all", "KSPP/hardening.config",
     "Randomize slab freelist pointer order at cache creation"),
    ("CONFIG_SLAB_FREELIST_HARDENED", "allocator", "y", "all", "KSPP/hardening.config",
     "XOR-obfuscate slab freelist pointers and detect double free"),
    ("CONFIG_SLAB_BUCKETS", "allocator", "y", "all", "KSPP/hardening.config",
     "Isolate dynamic usercopy allocations into dedicated kmalloc buckets"),
    ("CONFIG_SHUFFLE_PAGE_ALLOCATOR", "allocator", "y", "all", "KSPP/hardening.config",
     "Randomize page allocator freelists"),
    ("CONFIG_RANDOM_KMALLOC_CACHES", "allocator", "y", "all", "KSPP/hardening.config",
     "Split normal kmalloc caches into multiple randomized pools"),

    # 5. Heap, stack, and caller-register zeroing (KSPP + hardening.config)
    ("CONFIG_INIT_ON_ALLOC_DEFAULT_ON", "memory_init", "y", "all", "KSPP/hardening.config",
     "Zero-initialize all page and heap allocations by default"),
    ("CONFIG_INIT_ON_FREE_DEFAULT_ON", "memory_init", "y", "all", "KSPP/hardening.config",
     "Zero-erase heap and page memory upon free"),
    ("CONFIG_INIT_STACK_ALL_ZERO", "memory_init", "y", "all", "KSPP/hardening.config",
     "Zero-initialize all automatic stack variables (-ftrivial-auto-var-init=zero)"),
    ("CONFIG_ZERO_CALL_USED_REGS", "memory_init", "y", "all", "KSPP",
     "Zero caller-used registers before returning from functions"),
    ("CONFIG_KSTACK_ERASE", "memory_init", "y", "all", "KSPP/hardening.config",
     "Erase used kernel stack depth before returning from syscalls"),

    # 6. Bounds, usercopy, and structure corruption checks (KSPP + hardening.config)
    ("CONFIG_HARDENED_USERCOPY", "bounds", "y", "all", "KSPP/hardening.config",
     "Validate object bounds on copy_to_user / copy_from_user"),
    ("CONFIG_FORTIFY_SOURCE", "bounds", "y", "all", "KSPP/hardening.config",
     "Compile- and run-time bounds checking on string and memcpy helpers"),
    ("CONFIG_UBSAN", "bounds", "y", "all", "KSPP/hardening.config",
     "Undefined Behavior Sanitizer core"),
    ("CONFIG_UBSAN_BOUNDS", "bounds", "y", "all", "KSPP/hardening.config",
     "Array index bounds sanitizer"),
    ("CONFIG_UBSAN_TRAP", "bounds", "y", "all", "KSPP/hardening.config",
     "Trap immediately on UBSAN check failure"),
    ("CONFIG_KFENCE", "bounds", "y", "all", "KSPP/hardening.config",
     "Low-overhead sampling heap OOB and UAF detector"),
    ("CONFIG_LIST_HARDENED", "bounds", "y", "all", "KSPP/hardening.config",
     "Validate linked-list pointer integrity on insert and delete"),
    ("CONFIG_BUG_ON_DATA_CORRUPTION", "bounds", "y", "all", "KSPP",
     "Trap immediately when kernel data structure corruption is detected"),

    # 7. Access control and attack-surface reduction (KSPP + TECHO5 security baseline)
    ("CONFIG_SECURITY", "access_control", "y", "all", "KSPP/TECHO5-security",
     "Linux Security Module framework"),
    ("CONFIG_SECURITY_DMESG_RESTRICT", "access_control", "y", "all", "KSPP/TECHO5-security",
     "Restrict unprivileged reading of the kernel ring buffer"),
    ("CONFIG_SECURITY_YAMA", "access_control", "y", "all", "KSPP/TECHO5-security",
     "Yama ptrace restriction LSM"),
    ("CONFIG_SECCOMP", "access_control", "y", "all", "KSPP/hardening.config",
     "Seccomp syscall filtering"),
    ("CONFIG_SECCOMP_FILTER", "access_control", "y", "all", "KSPP/hardening.config",
     "Seccomp BPF syscall filter programs"),
    ("CONFIG_SYN_COOKIES", "access_control", "y", "all", "KSPP/hardening.config",
     "TCP SYN cookie flood protection"),
    ("CONFIG_BPF_UNPRIV_DEFAULT_OFF", "attack_surface", "y", "all", "KSPP/TECHO5-security",
     "Disable unprivileged bpf() syscall permanently by default"),
    ("CONFIG_BPF_JIT_ALWAYS_ON", "attack_surface", "y", "all", "KSPP/TECHO5-security",
     "Compile out eBPF interpreter in favor of JIT"),
    ("CONFIG_STRICT_DEVMEM", "attack_surface", "y", "all", "KSPP/hardening.config",
     "Block /dev/mem access to System RAM"),
    ("CONFIG_IO_STRICT_DEVMEM", "attack_surface", "y", "all", "KSPP/hardening.config",
     "Block /dev/mem access to driver-claimed MMIO regions"),
    ("CONFIG_DEVKMEM", "attack_surface", "n", "all", "KSPP/TECHO5-security",
     "Disable legacy /dev/kmem virtual kernel memory device"),
    ("CONFIG_PROC_KCORE", "attack_surface", "n", "all", "KSPP/hardening.config",
     "Disable /proc/kcore ELF view of physical memory"),
    ("CONFIG_USERFAULTFD", "attack_surface", "n", "all", "KSPP/TECHO5-security",
     "Disable userfaultfd() heap-spray timing primitive"),
    ("CONFIG_LEGACY_TIOCSTI", "attack_surface", "n", "all", "KSPP/TECHO5-security",
     "Disable legacy TIOCSTI terminal input injection ioctl"),
    ("CONFIG_LDISC_AUTOLOAD", "attack_surface", "n", "all", "KSPP/hardening.config",
     "Prevent unprivileged TTY line-discipline module autoload"),
    ("CONFIG_LEGACY_PTYS", "attack_surface", "n", "all", "KSPP/hardening.config",
     "Disable legacy BSD pseudo-terminals"),
    ("CONFIG_COMPAT_BRK", "attack_surface", "n", "all", "KSPP/hardening.config",
     "Keep userspace brk heap ASLR enabled"),
    ("CONFIG_COMPAT_VDSO", "attack_surface", "n", "all", "KSPP/hardening.config",
     "Disable fixed-address compat vDSO"),
    ("CONFIG_KALLSYMS_ALL", "attack_surface", "n", "all", "KSPP/TECHO5-security",
     "Omit non-text data variables from /proc/kallsyms"),

    # 8. No debugfs, kernel debuggers, or live kernel replacement in release images
    ("CONFIG_DEBUG_FS", "no_debug", "n", "all", "TECHO5-security",
     "Disable debugfs in release builds"),
    ("CONFIG_CFG80211_DEBUGFS", "no_debug", "n", "all", "TECHO5-security",
     "Disable cfg80211 Wi-Fi debugfs hooks"),
    ("CONFIG_KGDB", "no_debug", "n", "all", "KSPP/TECHO5-security",
     "Disable in-kernel KGDB debugger"),
    ("CONFIG_MAGIC_SYSRQ", "no_debug", "n", "all", "KSPP/TECHO5-security",
     "Disable Magic SysRq key combinations"),
    ("CONFIG_KEXEC", "no_debug", "n", "all", "KSPP/TECHO5-security",
     "Disable kexec_load live kernel replacement"),
    ("CONFIG_KEXEC_FILE", "no_debug", "n", "all", "KSPP/TECHO5-security",
     "Disable kexec_file_load live kernel replacement"),
    ("CONFIG_HIBERNATION", "no_debug", "n", "all", "KSPP/TECHO5-security",
     "Disable hibernation swap image loading"),

    # 9. WPA2 / WPA3-SAE / 802.11w PMF crypto & TECHO5 firewall support
    ("CONFIG_CRYPTO_CCM", "wifi_security", ("y", "m"), "all", "TECHO5-security",
     "AES-CCM cipher mode for WPA2-CCMP"),
    ("CONFIG_CRYPTO_GCM", "wifi_security", ("y", "m"), "all", "TECHO5-security",
     "AES-GCM cipher mode for WPA3"),
    ("CONFIG_CRYPTO_CMAC", "wifi_security", ("y", "m"), "all", "TECHO5-security",
     "AES-CMAC for 802.11w Protected Management Frames (BIP)"),
    ("CONFIG_CRYPTO_SHA256", "wifi_security", ("y", "m", "builtin"), "all", "TECHO5-security",
     "SHA-256 for WPA2-PSK-SHA256, WPA3-SAE, and PMF"),
    ("CONFIG_CRYPTO_ECDH", "wifi_security", ("y", "m"), "all", "TECHO5-security",
     "Elliptic-curve Diffie-Hellman primitives for WPA3-SAE"),
    ("CONFIG_NETFILTER", "netfilter", "y", "all", "TECHO5-security",
     "Netfilter packet filtering for techo5-firewall"),
    ("CONFIG_IP_NF_IPTABLES", "netfilter", "y", "all", "TECHO5-security",
     "IPv4 iptables for wlan0 inbound and video-decoder fences"),
    ("CONFIG_IP6_NF_IPTABLES", "netfilter", "y", "all", "TECHO5-security",
     "IPv6 ip6tables for wlan0 inbound and video-decoder fences"),

    # 10. eMMC flash-wear protections (docs/mainline-plan.md Rule 8 and docs/security.md)
    ("CONFIG_EXT4_FS", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "ext4 filesystem accepting ro root and noatime+commit=60 userdata"),
    ("CONFIG_TMPFS", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "tmpfs RAM mounts for /run, /tmp, /var/log, /var/tmp, /dev/shm, and BT cache"),
    ("CONFIG_SWAP", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "Swap subsystem for compressed in-RAM zram"),
    ("CONFIG_ZRAM", "emmc_protection", ("y", "m"), "all", "TECHO5-eMMC",
     "Compressed RAM swap device (never flash swap)"),
    ("CONFIG_ZRAM_WRITEBACK", "emmc_protection", "n", "all", "TECHO5-eMMC",
     "Forbid zram backing-device writeback to eMMC"),
    ("CONFIG_PSTORE_BLK", "emmc_protection", "n", "all", "TECHO5-eMMC",
     "Forbid pstore crash dumps directly to raw eMMC block devices"),
    ("CONFIG_BLOCK", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "Block layer per-device I/O accounting"),
    ("CONFIG_MMC", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "MMC/eMMC subsystem"),
    ("CONFIG_MMC_BLOCK", "emmc_protection", "y", "all", "TECHO5-eMMC",
     "Expose /sys/block/mmcblk0/stat sectors written & discarded for HA sensor"),
]


def load_config_input(path):
    """Read a kernel config from .config, .config.gz, or Android boot-*.img.

    Returns (cfg_bytes, source_kind, boot_image_sha256_or_none).
    """
    with open(path, "rb") as f:
        raw = f.read()
    if raw[:8] == bootimg.BOOT_MAGIC:
        boot_sha = hashlib.sha256(raw).hexdigest()
        extracted = check_source.embedded_config(raw)
        if extracted is None:
            raise ValueError("%s carries no embedded CONFIG_IKCONFIG payload" % path)
        return extracted, "boot_image_ikconfig", boot_sha
    if raw[:2] == b"\x1f\x8b":
        decomp, rest = bootimg.gunzip_all(raw, max_bytes=MAX_CONFIG_BYTES)
        if rest:
            raise ValueError("%s carries trailing data after gzip stream" % path)
        return decomp, "config_gz", None
    if len(raw) > MAX_CONFIG_BYTES:
        raise ValueError("%s exceeds %d-byte config size limit" % (path, MAX_CONFIG_BYTES))
    return raw, "config_file", None


def detect_arch(cfg, baseline, explicit_arch=None):
    """Determine target kernel architecture ('arm64' or 'arm')."""
    if explicit_arch:
        return explicit_arch
    if baseline.get("arch") in ("arm64", "arm"):
        return baseline["arch"]
    if cfg.get("CONFIG_ARM64") == "y":
        return "arm64"
    if cfg.get("CONFIG_ARM") == "y":
        return "arm"
    soc = str(baseline.get("soc", "")).lower()
    if "arm32" in soc or baseline.get("board", "").endswith("-arm"):
        return "arm"
    return "arm64"


def normalize_baseline(raw_baseline, up_cfg=None):
    """Support both M0/B1 baseline JSONs (required_enabled/required_disabled/documented_exceptions)
    and A1 expected_results/waivers/arch_not_applicable baseline JSONs without inspecting candidate cfg."""
    if not isinstance(raw_baseline, dict):
        raise ValueError("baseline JSON must be an object")

    has_canonical = bool(
        raw_baseline.get("required_enabled")
        or raw_baseline.get("required_disabled")
        or raw_baseline.get("required_values")
    )
    has_expected = bool(raw_baseline.get("expected_results"))
    if not has_canonical and not has_expected:
        raise ValueError("baseline JSON carries neither required_enabled/required_disabled nor expected_results")

    if has_canonical:
        return {
            "board": raw_baseline.get("board", "unknown"),
            "soc": raw_baseline.get("soc", "unknown"),
            "arch": raw_baseline.get("arch"),
            "kernel_series": raw_baseline.get("kernel_series", "6.18"),
            "required_enabled": dict(raw_baseline.get("required_enabled", {})),
            "required_values": dict(raw_baseline.get("required_values", {})),
            "required_disabled": list(raw_baseline.get("required_disabled", [])),
            "documented_exceptions": dict(raw_baseline.get("documented_exceptions", {})),
        }

    # Convert expected_results + waivers + arch_not_applicable schema into normalized form.
    ref_desired = {sym: des for sym, _cat, des, _arch, _src, _desc in REFERENCE_CHECKS}
    if up_cfg is None:
        with open(check_hardening.DEFAULT_UPSTREAM_HARDENING, "rb") as up_f:
            up_cfg = check_hardening.parse_config(up_f.read())
    req_en = {}
    req_vals = dict(raw_baseline.get("required_values", {}))
    req_dis = []
    doc_exc = {}
    waivers = raw_baseline.get("waivers", {})
    waived_values = raw_baseline.get("waived_values", {})
    arch_na = raw_baseline.get("arch_not_applicable", {})

    for sym, raw_verdict in sorted(raw_baseline.get("expected_results", {}).items()):
        verdict_str = str(raw_verdict).strip()
        verdict, sep, explicit_val = verdict_str.partition(":")
        des = ref_desired.get(sym, up_cfg.get(sym))
        if verdict == "PASS":
            if sep and explicit_val:
                des = explicit_val
            if des == "n":
                req_dis.append(sym)
            elif isinstance(des, tuple):
                req_en[sym] = [x for x in des if x != "builtin"]
            elif des is not None:
                if des in ("y", "m"):
                    req_en[sym] = des
                else:
                    req_vals[sym] = des
            else:
                if sym.endswith(("DBG", "DEBUG", "DEBUGFS", "TRACING", "DEVPORT", "CRASH_DUMP", "USER_NS", "FW_LOADER_USER_HELPER")):
                    req_dis.append(sym)
                else:
                    req_en[sym] = "y"
        elif verdict == "WAIVED":
            reason = waivers.get(sym, "").strip()
            if sym in up_cfg:
                up_want = up_cfg[sym]
            elif isinstance(des, tuple):
                up_want = des[0]
            elif isinstance(des, str):
                up_want = des
            else:
                up_want = "y"
            if sep and explicit_val:
                actual = explicit_val
            elif sym in waived_values:
                actual = str(waived_values[sym]).strip()
            else:
                actual = "n" if up_want != "n" else "y"
            doc_exc[sym] = {
                "actual": actual,
                "upstream_hardening": up_want,
                "reason": reason,
            }
        else:
            raise ValueError("expected_results[%s]: unsupported verdict %r" % (sym, raw_verdict))

    for sym, reason in sorted(arch_na.items()):
        if sym not in doc_exc:
            doc_exc[sym] = {
                "actual": "n",
                "upstream_hardening": up_cfg.get(sym, "y"),
                "reason": reason,
            }

    return {
        "board": raw_baseline.get("board", "unknown"),
        "soc": raw_baseline.get("soc", "unknown"),
        "arch": raw_baseline.get("arch"),
        "kernel_series": raw_baseline.get("kernel_series", "6.18"),
        "required_enabled": req_en,
        "required_values": req_vals,
        "required_disabled": req_dis,
        "documented_exceptions": doc_exc,
    }


def _crypto_satisfied(sym, got, cfg):
    """In Linux 6.18 CONFIG_CRYPTO_SHA256 can also be satisfied via CONFIG_CRYPTO_LIB_SHA256=y."""
    if got in ("y", "m"):
        return True
    if sym == "CONFIG_CRYPTO_SHA256" and cfg.get("CONFIG_CRYPTO_LIB_SHA256") in ("y", "m"):
        return True
    return False


def generate_report(
    cfg_bytes,
    raw_baseline,
    *,
    upstream_bytes=None,
    readme_text=None,
    scan_dirs=None,
    release_version=None,
    source_kind="config_file",
    boot_image_sha256=None,
    baseline_bytes=None,
    explicit_arch=None,
    strict_reference=False,
):
    """Evaluate cfg_bytes and return (errors, text_report, structured_dict)."""
    if isinstance(cfg_bytes, str):
        cfg_bytes = cfg_bytes.encode("utf-8")
    if upstream_bytes is None:
        with open(check_hardening.DEFAULT_UPSTREAM_HARDENING, "rb") as f:
            upstream_bytes = f.read()
    elif isinstance(upstream_bytes, str):
        upstream_bytes = upstream_bytes.encode("utf-8")

    cfg = check_hardening.parse_config(cfg_bytes)
    up_cfg = check_hardening.parse_config(upstream_bytes)
    baseline = normalize_baseline(raw_baseline, up_cfg=up_cfg)
    arch = detect_arch(cfg, baseline, explicit_arch=explicit_arch)

    cfg_sha = hashlib.sha256(cfg_bytes).hexdigest()
    up_sha = hashlib.sha256(upstream_bytes).hexdigest()
    bl_sha = (
        hashlib.sha256(baseline_bytes).hexdigest()
        if baseline_bytes is not None
        else hashlib.sha256(
            json.dumps(raw_baseline, sort_keys=True, separators=(",", ":")).encode("utf-8")
        ).hexdigest()
    )

    board = baseline["board"]
    soc = baseline["soc"]
    series = baseline["kernel_series"]
    localver = cfg.get("CONFIG_LOCALVERSION", '""').strip('"')
    exceptions = baseline["documented_exceptions"]

    errors = []

    # --- 1. Upstream kernel/configs/hardening.config comparison ---
    upstream_rows = []
    for sym, up_want in sorted(up_cfg.items()):
        got = cfg.get(sym, "n")
        exc = exceptions.get(sym)
        if got == up_want:
            note = "matches upstream hardening.config"
            if exc is not None and exc.get("actual") != got:
                # Config improved over a recorded exception!
                note = "improved over documented exception (was actual=%s)" % exc.get("actual")
            upstream_rows.append({
                "symbol": sym,
                "upstream": up_want,
                "actual": got,
                "status": "MATCH",
                "reason": note,
            })
        elif exc is not None:
            reason = exc.get("reason", "").strip()
            want_actual = exc.get("actual", "n")
            rec_up = exc.get("upstream_hardening", "")
            if not reason:
                errors.append("documented_exceptions[%s] has an empty reason" % sym)
                status = "FAIL"
            elif rec_up and rec_up != up_want:
                errors.append(
                    "documented_exceptions[%s] records upstream_hardening=%s, but hardening.config has %s"
                    % (sym, rec_up, up_want)
                )
                status = "FAIL"
            elif got != want_actual:
                errors.append(
                    "documented_exceptions[%s] expects actual=%s, but config has %s"
                    % (sym, want_actual, got)
                )
                status = "FAIL"
            else:
                status = "EXCEPTION"
            upstream_rows.append({
                "symbol": sym,
                "upstream": up_want,
                "actual": got,
                "status": status,
                "reason": reason or "missing exception reason",
            })
        else:
            errors.append(
                "upstream hardening.config sets %s=%s, but config has %s with no documented exception"
                % (sym, up_want, got)
            )
            upstream_rows.append({
                "symbol": sym,
                "upstream": up_want,
                "actual": got,
                "status": "FAIL",
                "reason": "undocumented divergence from kernel/configs/hardening.config",
            })

    # --- 2. Reference catalog (kernel-hardening-checker / KSPP + TECHO5 security & eMMC) ---
    baseline_en = baseline["required_enabled"]
    baseline_dis = set(baseline["required_disabled"])
    baseline_vals = baseline["required_values"]

    reference_rows = []
    for sym, cat, desired, arch_scope, src, desc in REFERENCE_CHECKS:
        got = cfg.get(sym, "n")
        if isinstance(desired, tuple):
            want_str = "|".join(x for x in desired if x != "builtin")
            if "builtin" in desired:
                matched = _crypto_satisfied(sym, got, cfg)
            else:
                matched = got in desired
        else:
            want_str = desired
            matched = (got == desired)

        if arch_scope != "all" and arch_scope != arch:
            ref_status = "N/A"
            detail = "%s (%s-only)" % (desc, arch_scope)
        elif matched:
            ref_status = "OK"
            detail = desc
            if sym == "CONFIG_CRYPTO_SHA256" and got == "n" and cfg.get("CONFIG_CRYPTO_LIB_SHA256") in ("y", "m"):
                got = "via_LIB_SHA256"
        elif sym in exceptions and exceptions[sym].get("actual") == got and exceptions[sym].get("reason", "").strip():
            ref_status = "WAIVED"
            detail = exceptions[sym]["reason"].strip()
        else:
            in_enforced = (
                sym in up_cfg
                or sym in baseline_en
                or sym in baseline_dis
                or sym in baseline_vals
                or strict_reference
            )
            ref_status = "FAIL" if in_enforced else "NOTE"
            detail = "%s (desired %s, got %s)" % (desc, want_str, got)
            if strict_reference and sym not in up_cfg and sym not in baseline_en and sym not in baseline_dis:
                errors.append("reference check %s failed: desired %s, got %s" % (sym, want_str, got))

        reference_rows.append({
            "category": cat,
            "symbol": sym,
            "source": src,
            "desired": want_str,
            "actual": got,
            "status": ref_status,
            "detail": detail,
        })

    # --- 3. Per-board baseline diff (regressions, improvements, waivers, README check) ---
    regressions = []
    improvements = []
    baseline_rows = []

    for sym, want in sorted(baseline_en.items()):
        got = cfg.get(sym, "n")
        allowed = want if isinstance(want, (list, tuple)) else [want]
        want_str = "|".join(allowed)
        if got not in allowed:
            msg = "%s regressed: got=%s, baseline requires %s" % (sym, got, want_str)
            regressions.append(msg)
            errors.append(msg)
            baseline_rows.append(("REGRESSED", sym, "got=%s want=%s" % (got, want_str)))
        else:
            baseline_rows.append(("PASS", sym, "=%s" % got))

    for sym, want in sorted(baseline_vals.items()):
        got = cfg.get(sym, "n")
        if got != want:
            msg = "%s regressed: got=%s, baseline requires %s" % (sym, got, want)
            regressions.append(msg)
            errors.append(msg)
            baseline_rows.append(("REGRESSED", sym, "got=%s want=%s" % (got, want)))
        else:
            baseline_rows.append(("PASS", sym, "=%s" % got))

    for sym in sorted(baseline_dis):
        got = cfg.get(sym, "n")
        if got != "n":
            msg = "%s regressed: got=%s, baseline requires disabled (n)" % (sym, got)
            regressions.append(msg)
            errors.append(msg)
            baseline_rows.append(("REGRESSED", sym, "got=%s want=n" % got))
        else:
            baseline_rows.append(("PASS", sym, "is not set"))

    for sym, exc in sorted(exceptions.items()):
        got = cfg.get(sym, "n")
        want_actual = exc.get("actual", "n")
        up_want = exc.get("upstream_hardening", "")
        reason = exc.get("reason", "").strip()
        if not reason:
            msg = "documented_exceptions[%s] has an empty reason" % sym
            if msg not in errors:
                errors.append(msg)
            baseline_rows.append(("FAIL", sym, "empty exception reason"))
        elif got == up_want and got != want_actual:
            # Improved to match upstream hardening!
            imp = "%s improved from waived %s to upstream %s" % (sym, want_actual, got)
            improvements.append(imp)
            baseline_rows.append(("IMPROVED", sym, "actual=%s now matches upstream" % got))
        elif got != want_actual:
            msg = "documented_exceptions[%s] expects actual=%s, but config has %s" % (sym, want_actual, got)
            regressions.append(msg)
            if msg not in errors:
                errors.append(msg)
            baseline_rows.append(("REGRESSED", sym, "got=%s expected_waived=%s" % (got, want_actual)))
        else:
            baseline_rows.append(("WAIVED", sym, "actual=%s (upstream=%s): %s" % (got, up_want, reason)))
        if readme_text is not None and sym not in readme_text:
            msg = "exception %s is not documented in README" % sym
            errors.append(msg)

    perm_errors = []
    if scan_dirs:
        for d in scan_dirs:
            perm_errors.extend(check_hardening.scan_world_writable_dir(d))
        errors.extend(perm_errors)

    overall = "FAIL" if errors else "PASS"
    up_match_n = sum(1 for r in upstream_rows if r["status"] == "MATCH")
    up_exc_n = sum(1 for r in upstream_rows if r["status"] == "EXCEPTION")
    up_fail_n = sum(1 for r in upstream_rows if r["status"] == "FAIL")
    ref_ok_n = sum(1 for r in reference_rows if r["status"] == "OK")
    ref_waived_n = sum(1 for r in reference_rows if r["status"] == "WAIVED")
    ref_fail_n = sum(1 for r in reference_rows if r["status"] == "FAIL")
    ref_note_n = sum(1 for r in reference_rows if r["status"] == "NOTE")
    ref_na_n = sum(1 for r in reference_rows if r["status"] == "N/A")

    lines = [
        "# TECHO5 Kernel Hardening & eMMC Protection Attestation Report",
        "format: %s" % REPORT_FORMAT,
        "board: %s" % board,
        "soc: %s" % soc,
        "arch: %s" % arch,
        "kernel_series: %s" % series,
        "localversion: %s" % (localver or "(none)"),
    ]
    if release_version:
        lines.append("release_version: %s" % release_version)
    lines.append("config_source: %s" % source_kind)
    if boot_image_sha256:
        lines.append("boot_image_sha256: %s" % boot_image_sha256)
    lines.extend([
        "config_sha256: %s" % cfg_sha,
        "upstream_hardening_sha256: %s" % up_sha,
        "baseline_sha256: %s" % bl_sha,
        "status: %s" % overall,
        "upstream_summary: MATCH=%d EXCEPTION=%d FAIL=%d TOTAL=%d"
        % (up_match_n, up_exc_n, up_fail_n, len(upstream_rows)),
        "reference_summary: OK=%d WAIVED=%d FAIL=%d NOTE=%d NA=%d TOTAL=%d"
        % (ref_ok_n, ref_waived_n, ref_fail_n, ref_note_n, ref_na_n, len(reference_rows)),
        "baseline_diff_summary: PASS=%d WAIVED=%d IMPROVED=%d REGRESSED=%d"
        % (
            sum(1 for r in baseline_rows if r[0] == "PASS"),
            sum(1 for r in baseline_rows if r[0] == "WAIVED"),
            len(improvements),
            len(regressions),
        ),
        "world_writable_node_violations: %d" % len(perm_errors),
        "",
        "## 1. Upstream kernel/configs/hardening.config Comparison",
        "%-40s %-10s %-10s %-10s %s" % ("OPTION", "UPSTREAM", "ACTUAL", "STATUS", "DETAIL"),
        "-" * 116,
    ])
    for r in upstream_rows:
        lines.append(
            "%-40s %-10s %-10s %-10s %s"
            % (r["symbol"], r["upstream"], r["actual"], r["status"], r["reason"])
        )

    lines.extend([
        "",
        "## 2. Reference Hardening Checks (kernel-hardening-checker / KSPP + TECHO5 Security & eMMC)",
        "%-16s %-38s %-10s %-14s %-8s %-22s %s"
        % ("CATEGORY", "OPTION", "DESIRED", "ACTUAL", "STATUS", "REFERENCE", "DETAIL"),
        "-" * 140,
    ])
    for r in reference_rows:
        lines.append(
            "%-16s %-38s %-10s %-14s %-8s %-22s %s"
            % (r["category"], r["symbol"], r["desired"], r["actual"], r["status"], r["source"], r["detail"])
        )

    lines.extend([
        "",
        "## 3. Per-Board Baseline Diff (%s)" % board,
        "regressions: %d" % len(regressions),
        "improvements: %d" % len(improvements),
    ])
    for imp in improvements:
        lines.append("IMPROVED: %s" % imp)
    for st, sym, detail in baseline_rows:
        lines.append("%-10s %-40s %s" % (st, sym, detail))

    if errors:
        lines.extend(["", "## 4. Failures"])
        for err in errors:
            lines.append("FAIL: %s" % err)

    text_report = "\n".join(lines) + "\n"
    structured = {
        "format": REPORT_FORMAT,
        "board": board,
        "soc": soc,
        "arch": arch,
        "kernel_series": series,
        "localversion": localver,
        "release_version": release_version,
        "config_source": source_kind,
        "boot_image_sha256": boot_image_sha256,
        "config_sha256": cfg_sha,
        "upstream_hardening_sha256": up_sha,
        "baseline_sha256": bl_sha,
        "status": overall,
        "upstream": upstream_rows,
        "reference": reference_rows,
        "baseline_diff": {
            "regressions": regressions,
            "improvements": improvements,
            "controls": [
                {"status": st, "symbol": sym, "detail": detail}
                for st, sym, detail in baseline_rows
            ],
        },
        "world_writable_violations": perm_errors,
        "errors": errors,
    }
    return errors, text_report, structured


def update_sha256sums(sums_path, asset_path):
    """Deterministically insert or replace `<sha256>  <basename>` in a SHA256SUMS file."""
    with open(asset_path, "rb") as f:
        digest = hashlib.sha256(f.read()).hexdigest()
    base = os.path.basename(asset_path)
    new_line = "%s  %s" % (digest, base)

    kept = []
    replaced = False
    if os.path.isfile(sums_path):
        with open(sums_path, "r", encoding="utf-8") as f:
            for raw in f:
                ln = raw.strip()
                if not ln:
                    continue
                parts = ln.split(None, 1)
                if len(parts) == 2 and parts[1].lstrip("*") == base:
                    if not replaced:
                        kept.append(new_line)
                        replaced = True
                else:
                    kept.append(ln)
    if not replaced:
        kept.append(new_line)

    os.makedirs(os.path.dirname(os.path.abspath(sums_path)), exist_ok=True)
    with open(sums_path, "w", encoding="utf-8", newline="\n") as f:
        f.write("\n".join(kept) + "\n")
    return digest


def main(argv=None):
    ap = argparse.ArgumentParser(
        description=__doc__,
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    ap.add_argument("--baseline", default=check_hardening.DEFAULT_BASELINE,
                    help="recorded per-board hardening/eMMC baseline JSON")
    ap.add_argument("--upstream-hardening", default=check_hardening.DEFAULT_UPSTREAM_HARDENING,
                    help="path to upstream kernel/configs/hardening.config")
    ap.add_argument("--readme", default=check_hardening.DEFAULT_README,
                    help="README documenting board hardening exceptions")
    ap.add_argument("--no-readme-check", action="store_true",
                    help="skip checking README for documented exception names")
    ap.add_argument("--scan-dir", action="append",
                    help="directory of patches/sources to scan for world-writable nodes")
    ap.add_argument("--arch", choices=("arm64", "arm"),
                    help="override architecture detection (default: auto from config/baseline)")
    ap.add_argument("--release-version",
                    help="optional release tag to record in report header (e.g. v1.6.73)")
    ap.add_argument("--strict-reference", action="store_true",
                    help="fail on any unwaived KSPP reference check even outside baseline")
    ap.add_argument("-o", "--output",
                    help="write deterministic release-asset text report to PATH")
    ap.add_argument("--json", dest="json_out",
                    help="write deterministic JSON report to PATH")
    ap.add_argument("--sha256sums",
                    help="record the generated --output report digest in SHA256SUMS")
    ap.add_argument("input",
                    help="kernel .config, /proc/config.gz, or boot-<board>.img")
    args = ap.parse_args(argv)

    if args.sha256sums and not args.output:
        ap.error("--sha256sums requires --output")

    try:
        cfg_bytes, source_kind, boot_sha = load_config_input(args.input)
        with open(args.baseline, "rb") as f:
            bl_bytes = f.read()
        raw_baseline = json.loads(bl_bytes.decode("utf-8"))
        with open(args.upstream_hardening, "rb") as f:
            up_bytes = f.read()
        readme_text = None
        if not args.no_readme_check and args.readme:
            if not os.path.isfile(args.readme):
                print(
                    "FAIL: README file not found: %s (pass --no-readme-check to skip)" % args.readme,
                    file=sys.stderr,
                )
                return 1
            with open(args.readme, "r", encoding="utf-8") as f:
                readme_text = f.read()

        errors, text_report, structured = generate_report(
            cfg_bytes,
            raw_baseline,
            upstream_bytes=up_bytes,
            readme_text=readme_text,
            scan_dirs=args.scan_dir,
            release_version=args.release_version,
            source_kind=source_kind,
            boot_image_sha256=boot_sha,
            baseline_bytes=bl_bytes,
            explicit_arch=args.arch,
            strict_reference=args.strict_reference,
        )
    except (OSError, ValueError, EOFError, zlib.error, struct.error, json.JSONDecodeError) as e:
        print("FAIL: %s" % e, file=sys.stderr)
        return 1

    if args.output:
        os.makedirs(os.path.dirname(os.path.abspath(args.output)), exist_ok=True)
        with open(args.output, "w", encoding="utf-8", newline="\n") as f:
            f.write(text_report)
    else:
        sys.stdout.write(text_report)

    if args.json_out:
        os.makedirs(os.path.dirname(os.path.abspath(args.json_out)), exist_ok=True)
        with open(args.json_out, "w", encoding="utf-8", newline="\n") as f:
            json.dump(structured, f, indent=2, sort_keys=True)
            f.write("\n")

    if errors:
        for e in errors:
            print("FAIL:", e, file=sys.stderr)
        return 1

    if args.sha256sums and args.output:
        digest = update_sha256sums(args.sha256sums, args.output)
        if args.output:
            print(
                "OK: %s (%s) -> %s (%s)"
                % (structured["board"], structured["config_sha256"][:12], os.path.basename(args.output), digest[:12])
            )
    elif args.output:
        print(
            "OK: %s hardening report written to %s (config_sha256=%s)"
            % (structured["board"], args.output, structured["config_sha256"])
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
