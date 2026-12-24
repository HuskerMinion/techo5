# Kernel Security and eMMC Wear Protections

This document defines the provable-security and eMMC flash-wear checks shared by TECHO5's mainline
Linux 6.18 LTS kernel stages (`docs/mainline-plan.md`, including Rule 1 on keeping Amazon's boot
chain, Rule 7 on reproducible board recipes and GPL source archives, and Rule 8 on eMMC daily
writes against the 35 MB/day baseline).

## Scope and physical-access boundary

- **In scope (network and local-process attackers):** nearby Wi-Fi/Bluetooth frames, untrusted local
  network traffic on `wlan0` and VPN interfaces, unprivileged local processes (`streaming`,
  `techo5-video`, `techo5-dns`, `avahi`, `messagebus`, and isolated add-on UIDs), and unintentional
  eMMC flash wear across kernel upgrades.
- **Out of scope (physical access):** Echo devices keep Amazon's boot chain unlocked via `kaeru` (or
  `lk2nd` on the ThinkSmart View) so owners never risk relocking a unit by flashing bootloader
  partitions (`docs/mainline-plan.md` Rule 1). Someone holding the physical device with a USB cable
  can boot recovery or reflash it, as today.

## Active today vs. planned per-board stage wiring

- **Implemented and tested today:**
  - Shared build-time and release-asset verification tools (`tools/linux/mainline/hardening_report.py`,
    `tools/linux/mainline/check_hardening.py`, `tools/linux/mainline/check_source.py`,
    `tools/linux/mainline/verify_source_rebuild.sh`, and `tools/linux/mainline/compare_emmc_writes.py`).
  - Read-only on-device self-check (`techo5 tools security-check` in `echod/internal/lib/seccheck`
    and `echod/internal/cli/echod/securitycheck.go`), Home Assistant's diagnostic `Security check`
    text sensor (`security_check`, `echod/internal/feature/diag/seccheck.go`), and the
    `=== security check ===` diagnostics bundle section (`echod/internal/feature/diag/bundle.go`),
    writing **zero bytes to flash** (with `/dev/mem` and `/proc/config.gz` cached once per boot).
  - Runtime boot hardening in `tools/linux/rootfs/etc/techo5/boot.sh` (`hidepid=2`,
    `dmesg_restrict=1`, `kptr_restrict=2`, `unprivileged_bpf_disabled=2` falling back to `1` on
    `< 5.13`, `yama.ptrace_scope=1` where Yama LSM is present, `sysrq=0`, `ctrl-alt-del=0`,
    `protected_symlinks=1`, `protected_hardlinks=1`, `protected_fifos=2` and `protected_regular=2`
    where supported, `/run` `0755` and bounded `/tmp` tmpfs) and the trial-boot settle gate
    (`t5_has_security_gate`, `trial_security`, `t5_kernel_trial_ok`).
  - **Trial settle-gate scope:** `boot.sh` enforces `--settle-gate --require-mainline` **only** when
    running a mainline (`>= 6.x`) trial kernel or slot that ships a board baseline JSON under
    `/usr/share/techo5/security/baseline*.json` (or when `TRIAL_NEEDS_SECURITY_CHECK=1` is set). On
    today's `3.18`/`4.4`/`4.9` vendor kernels and existing unbaselined `athena`, `skylight`, and
    `thinksmart` builds, `security-check` only reports in diagnostics and Home Assistant and never
    blocks trial settle or `techo5 tools kernel apply`. Of the released 6.18 systems, the Show 5 1st gen's
    (`checkers618`) ships its baseline; the others don't yet.
- **Planned as each mainline board and release stage lands:**
  - **Per-board Kconfig baselines:** merging `kernel/configs/hardening.config` +
    `tools/linux/mainline/hardening.config` and recording `hardening-baseline-<board>.json` in each
    mainline board recipe (`mt8163/`, `mt8516/`, Dot 4/5), plus a dedicated kernel-hardening stage
    for shipping `tools/linux/athena/kernel/` and `tools/linux/skylight/kernel/` builds (including
    `CONFIG_BPF_UNPRIV_DEFAULT_OFF=y`).
  - **Rootfs and release pipeline integration:** installing `/usr/share/techo5/security/baseline-<board>.json`
    in `tools/linux/mkrootfs.sh` and generating/attesting per-board `hardening_report.py` assets in
    `SHA256SUMS` via `tools/release.ps1` and CI build-provenance attestation.
  - **Hardware soak sign-off:** running >= 24-hour `compare_emmc_writes.py` captures on each physical
    board before promoting a mainline stage to opt-in or default (`docs/mainline-plan.md` Rules 6 and 8).

## Claims, proofs, and tests

| Claim | Build / Release Proof | Live Device Proof | Status & Automated Tests |
| --- | --- | --- | --- |
| Mainline board `.config` is checked against Linux `kernel/configs/hardening.config`, `kernel-hardening-checker` (KSPP) reference controls, and a recorded board baseline JSON, with every exception documented (`check_hardening.py` rejects stale waivers in-tree; `hardening_report.py` marks closed waivers `IMPROVED` across builds) | `tools/linux/mainline/hardening_report.py`, `tools/linux/mainline/upstream-hardening-6.18.config`, `tools/linux/mainline/hardening-baseline-common.json`, and `tools/linux/mainline/check_hardening.py` (per-board `SHA256SUMS` release publishing: **planned** per board stage) | `echod tools security-check` (`kernel_config`, `kernel_config_hash`) reads `/proc/config.gz` (`CONFIG_IKCONFIG_PROC=y`) and compares SHA-256 and symbols against `/usr/share/techo5/security/baseline-<board>.json` | Tested: `tools/test_mainline_security.py`, `tools/test_mainline_m0.py`, `echod/internal/lib/seccheck/seccheck_test.go` |
| No `debugfs`, `userfaultfd`, `TIOCSTI`, `KGDB`, `kexec`, `/dev/kmem`, `/proc/kcore`, bench image markers (`/etc/techo5-bench`, `/init.bench`, `/run/techo5/bench`), or debug/mitigation-off boot parameters (`nokaslr`, `mitigations=off`, `kpti=off`, `init_on_alloc=0`, `kgdb*`, `bench=1`) in hardened mainline images | `tools/linux/mainline/hardening.config` and `tools/linux/mainline/hardening_report.py` | `echod tools security-check` (`kernel_config`, `kernel_cmdline`, `mounts_root_and_tmpfs`) | Tested: `tools/test_mainline_security.py`, `echod/internal/lib/seccheck/seccheck_test.go` |
| Out-of-tree MT7668 Wi-Fi module recipe (`tools/linux/mainline/mt7668/`) compiles with `-Werror`, records active kernel hardening flags in its build manifest, enforces `CAP_NET_ADMIN` on private ioctls, disables kernel VFS file writes, and adds zero world-writable `proc`/`sysfs`/`debugfs`/`module_param` nodes | `tools/linux/mainline/mt7668/build-modules.sh`, `tools/linux/mainline/check_hardening.py`, and `tools/linux/mainline/check_source.py` | `echod tools security-check` (`world_writable_nodes`) walks `/sys/module`, `/proc/driver`, `/proc/net`, and `/proc/idme` with per-root bounds and `context` cancellation (`Skip` on legacy `< 6.x` vendor kernels without a baseline) | Tested: `tools/test_mainline_m0.py`, `tools/test_mainline_security.py`, `echod/internal/lib/seccheck/seccheck_test.go` |
| Published GPL `linux-6.18.56-techo5-<board>-source.tar.xz` archive matches the boot image's embedded `CONFIG_IKCONFIG` and rebuilds standalone into a byte-identical kernel image and DTB | `tools/linux/mainline/check_source.py` and `tools/linux/mainline/verify_source_rebuild.sh` | Running `/proc/config.gz` SHA-256 matches `config_sha256` in the generated hardening report | Tested: `tools/test_mainline_m0.py`, `tools/test_mainline_security.py` |
| Runtime kernel sysctls (`dmesg_restrict=1`, `kptr_restrict>=1` on mainline, `unprivileged_bpf_disabled>=1` when BPF syscall is present, `sysrq=0`, `ctrl-alt-del=0`, `protected_symlinks=1`, `protected_hardlinks=1`, plus `yama.ptrace_scope>=1`, `protected_fifos>=1`, and `protected_regular>=1` on kernels exposing them) and `/dev/mem` System RAM refusal (probed once per boot as root; Kconfig fallback when unprivileged) | `tools/linux/rootfs/etc/techo5/boot.sh` and `tools/linux/mainline/hardening.config` (`CONFIG_BPF_UNPRIV_DEFAULT_OFF=y` on shipping `athena`/`skylight` defconfigs: **planned** kernel follow-up) | `echod tools security-check` (`sysctl_kernel`, `sysctl_fs`, `devmem`) | Tested: `tools/test_mainline_security.py`, `echod/internal/lib/seccheck/seccheck_test.go`, `echod/internal/feature/diag/seccheck_test.go` |
| Non-loopback listeners match TECHO5's expected ports (`5555/tcp` adb always rejected on Linux images even with AirPlay 2 active; `22/tcp` only when SSH or root-owned `/run/dropbear-bench.pid` is active; AirPlay 2 dynamic ports restricted to `streaming` ephemeral sockets; the phone's own TCP or TLS port only while the very process that recorded it in `/run/techo5/sip-port` (its number, start time and root owner checked) holds that socket; RFC 6598 CGNAT / ULA PeerAPI and catalog-pinned add-on ports accounted for), and `wifi_security` passively inspects `wpa_cli status` to flag weak `WEP`/`TKIP` associations (or require `SAE` under `--require-wpa3`) without logging SSID/BSSID/IP | `tools/linux/rootfs/usr/local/sbin/techo5-firewall` and `tools/linux/mainline/mt7668/` (`MT76X8_WPA3=1` default) | `echod tools security-check` (`open_ports`, `wifi_security`) | Tested: `echod/internal/lib/seccheck/seccheck_test.go`, `echod/internal/cli/echod/securitycheck_test.go` |
| eMMC wear protections remain intact: `/` and `/store` read-only (except transient `slotctl` OTA updates); `/run`, `/tmp` (32 MiB), `/var/log`, `/var/tmp`, `/dev/shm`, and active `hci0` Bluetooth scan caches on `tmpfs` (with adapter MACs redacted); `/data` `ext4` without `discard` (`noatime` and `commit=60` required on mainline); `zram`-only swap without flash `backing_dev` or `pstore_blk`; `/sys/block/mmcblk0/stat` >= 15 fields on 6.18; and >= 24 h same-unit daily writes within `+10%` of today's kernel | `tools/linux/techo5-lib.sh`, `tools/linux/rootfs/etc/techo5/boot.sh`, and `tools/linux/mainline/compare_emmc_writes.py` (per-board 24 h hardware soak runs: **planned** per board stage) | `echod tools security-check` (`mounts_root_and_tmpfs`, `mounts_userdata_emmc`, `swap_and_pstore`, `emmc_stat`) and Home Assistant `flash_data_written` / `security_check` sensors (0 flash writes from `security-check`) | Tested: `tools/test_mainline_security.py`, `echod/internal/lib/seccheck/seccheck_test.go`, `echod/internal/hardware/metrics/flash_test.go` |
| A baselined mainline (`>= 6.x`) trial kernel or trial slot whose self-check fails never settles (with bounded retries and zero per-retry `/run/boot.log` growth), while today's unbaselined kernels and steady-state `kernel apply` boots are never blocked; verdict is exposed in diagnostics (`=== security check ===`) and Home Assistant (`sensor.<device>_security_check`) | `tools/linux/rootfs/etc/techo5/boot.sh` (`t5_has_security_gate`, `t5_security_ok`, `trial_security`, `t5_kernel_trial_ok`; `mkrootfs.sh` baseline installation: **planned** per board stage) | `techo5 tools security-check --settle-gate --require-mainline`, `echod/internal/feature/diag/seccheck.go`, and `echod/internal/feature/diag/bundle.go` | Tested: `tools/test_mainline_security.py`, `echod/internal/feature/diag/seccheck_test.go`, `echod/internal/cli/echod/securitycheck_test.go` |

## Verifying a build, a running device, and an eMMC soak

1. **Generate and verify a deterministic per-board hardening report:**
   ```sh
   python3 tools/linux/mainline/hardening_report.py \
     --baseline tools/linux/mainline/hardening-baseline-common.json \
     --output hardening-report-<board>.txt \
     boot-<board>.img
   ```
   The `config_sha256` line in the generated report matches `zcat /proc/config.gz | sha256sum` on any
   unit running `boot-<board>.img`.

2. **Run the read-only self-check on a unit (or inspect Home Assistant / the diagnostics bundle):**
   ```sh
   techo5 tools security-check
   ```
   Home Assistant exposes the live summary on the diagnostic `Security check` text sensor
   (`security_check`: `pass`, or `fail: <items>`) on units the rules apply to: a mainline (6.x) kernel
   or a board that ships a baseline. On the vendor kernels (Shows' 4.9, the Dots' 4.x and 5.4) a
   writable root, UBIFS userdata or an add-on's listener is how the device is built, so the sensor
   is not published there; the command and the diagnostics bundle's redacted item-by-item
   `=== security check ===` report still work everywhere.

3. **Compare daily eMMC writes on the same physical unit before promoting a new kernel stage:**
   ```sh
   # Print the read-only snapshot command (hashes CID/serial into a non-sensitive unit=id-<hex>):
   python3 tools/linux/mainline/compare_emmc_writes.py --print-capture-cmd

   # Compare the new 6.18 kernel soak against today's TECHO5 kernel soak (fails if > +10%):
   python3 tools/linux/mainline/compare_emmc_writes.py \
     --baseline today-soak.txt \
     --candidate mainline-soak.txt \
     --output emmc-comparison.md
   ```
