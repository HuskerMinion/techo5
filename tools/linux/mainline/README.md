# Shared mainline Linux 6.18 LTS kernel helpers

Shared build, boot-image, hardening/eMMC-verification, source-verification, and driver helpers for
TECHO5's mainline Linux 6.18 LTS kernels across Echo Show and Echo Dot generations
(`docs/mainline-plan.md`).

`tools/linux/athena/kernel/` delegates its common plumbing here while keeping its existing CLI and
producing byte-for-byte identical `boot-athena.img` and `linux-6.18.56-techo5-athena-source.tar.xz`
artifacts. Newer mainline board directories (`mt8163/`, `mt8516/`, and the MT8512 Dot 4 / MT8519
Dot 5 ports) source and invoke the same helpers directly.

## Upstream base

- Kernel: `https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.18.56.tar.xz`
- SHA-256: `4633bbda2ab95eaf2a7af4041236451d6759c72e6946265531af4b3aacefbf89`
- Pinned in `base.sh` (`T5_MAINLINE_KVER`, `T5_MAINLINE_KURL`, `T5_MAINLINE_KSHA256`).

## Layout

| Path | Purpose |
| --- | --- |
| `base.sh` | Pinned Linux 6.18.56 tarball URL/SHA-256, verified download helper (`t5_kbuild_fetch`), clean/in-place kernel tree setup (`t5_kbuild_prepare_tree`), reproducible `KBUILD_*` and `-fdebug-prefix-map` exports (`t5_kbuild_export_prefix_map`), `.config` assertions (`t5_kbuild_check_configs`, `t5_kbuild_check_netfilter` for `arm` and `arm64`), hardening baseline runner (`t5_kbuild_check_hardening`), deterministic GPL source archive packing (`t5_kbuild_pack_source`), and tarball-only rebuild hash verifier (`t5_kbuild_verify_source_rebuild`). |
| `hardening.config` | Shared release hardening and eMMC-protection Kconfig fragment layered on top of the kernel's `kernel/configs/hardening.config` (`docs/security.md` and `docs/mainline-plan.md`). |
| `upstream-hardening-6.18.config` | Pinned copy of Linux 6.18.56 `kernel/configs/hardening.config` used by `hardening_report.py` and `check_hardening.py` when generating reports from a standalone `.config` or `boot-<board>.img`. |
| `hardening-baseline-common.json` | Recorded common baseline of required enabled, disabled, and documented-exception `CONFIG_*` symbols for `check_hardening.py`, `hardening_report.py`, and `check_source.py`. |
| `check_hardening.py` | Verifies a built `.config` against a recorded per-board baseline JSON (and optional upstream `kernel/configs/hardening.config` + recipe `README.md`), scans patches/DTS/out-of-tree modules for world-writable `proc`/`sysfs`/`debugfs`/`module_param` nodes (across nested parentheses and casts), and writes a deterministic per-board report beside the boot image. |
| `hardening_report.py` | Generates the deterministic per-board release-asset hardening report (comparing `.config`, `/proc/config.gz`, or `boot-<board>.img` against `kernel/configs/hardening.config`, `kernel-hardening-checker` / KSPP reference controls, and the board baseline diff) and updates `SHA256SUMS` for CI provenance attestation. |
| `compare_emmc_writes.py` | Compares >= 24-hour on-device `/sys/block/mmcblk0/stat` eMMC write-rate soaks between today's TECHO5 kernel (accounting for `< 4.18` trim offsets) and a candidate mainline 6.18 kernel on the same physical unit, failing if daily writes increase by more than `10%` or if unscheduled discards occur (`docs/mainline-plan.md` Rule 8 and `docs/security.md`). |
| `verify_source_rebuild.sh` | Unpacks a generated `linux-6.18.56-techo5-<board>-source.tar.xz` into a clean directory, rebuilds the kernel and DTBs from that archive alone, and compares `SHA-256` hashes against the release output directory. |
| `bootimg.py` | Deterministic firmware-initramfs packer (`make_fw_cpio_gz`, SVR4 `newc` cpio + `mtime=0` gzip), Android boot image v0/v1 packer (`pack_boot_image`) with optional 512-byte MediaTek `"KERNEL"` (`0x58881688`) header and one or more appended DTBs, and boot image verifier (`check_boot_image`) supporting `arm64` `Image.gz`/`Image`, 32-bit `arm` `zImage`/`Image.gz`, FDT root `compatible` checks, and BL31 `atf_base` overlap checks. |
| `check_source.py` | Verifies the published `linux-6.18.56-techo5-*-source.tar.xz` GPL source archive (no out-of-tree paths, links, special files, or build artifacts; required patched sources present; no world-writable nodes in patched files; embedded `IKCONFIG` extracted from `boot-*.img` matches `<board>.config`; and optional `--baseline` hardening regression check). |
| `patches/mt7663/patch_mt7663.py` | Idempotent 6.18 patches for MediaTek MT7663 SDIO Wi-Fi + Bluetooth (`btmtksdio` public address re-apply, MT7663 P-256 -> P-192 link-key quirk, 8 s late `btmtksdio` registration, and `mt7663s` initramfs firmware hold), shared by Echo Show 8 2nd gen (`athena`), Echo Dot 4th gen (`brownie`, MT8512), and Echo Dot 5th gen (`cannoli`, MT8519). |
| `mt7668/` | Hardened out-of-tree Linux 6.18 LTS port of Amazon's GPL MediaTek MT7668 SDIO Wi-Fi driver (`mt76x8_wlan.ko`) for 32-bit `arm` and 64-bit `arm64`, built with `-Werror` and WPA3-SAE enabled by default. See `mt7668/README.md`. |

## Hardening policy and documented exceptions (`docs/security.md`)

Every new mainline board defconfig starts from the kernel's `kernel/configs/hardening.config` plus
`tools/linux/mainline/hardening.config`, keeping `CONFIG_IKCONFIG_PROC=y`,
`CONFIG_STACKPROTECTOR_STRONG=y`, `CONFIG_FORTIFY_SOURCE=y`, `CONFIG_HARDENED_USERCOPY=y`,
`CONFIG_STRICT_KERNEL_RWX=y`, `CONFIG_STRICT_MODULE_RWX=y`, `CONFIG_INIT_ON_ALLOC_DEFAULT_ON=y`,
`CONFIG_INIT_ON_FREE_DEFAULT_ON=y`, `CONFIG_INIT_STACK_ALL_ZERO=y`, `CONFIG_ZERO_CALL_USED_REGS=y`,
`CONFIG_SLAB_FREELIST_RANDOM=y`, `CONFIG_SLAB_FREELIST_HARDENED=y`, `CONFIG_LIST_HARDENED=y`,
`CONFIG_RANDOMIZE_BASE=y`, `CONFIG_STRICT_DEVMEM=y`, `CONFIG_IO_STRICT_DEVMEM=y`,
`CONFIG_SECURITY_DMESG_RESTRICT=y`, `CONFIG_SECURITY_YAMA=y`, `CONFIG_BPF_UNPRIV_DEFAULT_OFF=y`,
and turning off `CONFIG_DEBUG_FS`, `CONFIG_USERFAULTFD`, `CONFIG_LEGACY_TIOCSTI`, `CONFIG_KGDB`,
`CONFIG_KEXEC`, `CONFIG_KEXEC_FILE`, `CONFIG_PROC_KCORE`, `CONFIG_DEVKMEM`, `CONFIG_COMPAT_BRK`,
and `CONFIG_LEGACY_PTYS`.

Options from upstream `kernel/configs/hardening.config` that are disabled or adapted across GCC
arm/arm64 Echo builds (enforced by `check_hardening.py` against `hardening-baseline-common.json`):

| Option | Upstream `hardening.config` | TECHO5 setting | Reason |
| --- | --- | --- | --- |
| `CONFIG_CFI` | `y` | `n` | Kernel kCFI (`CC_HAS_CFI`) requires Clang; TECHO5 builds with GCC (`aarch64-linux-gnu-gcc` / `arm-linux-gnueabihf-gcc`) and keeps `CONFIG_ARM64_PTR_AUTH_KERNEL=y` and `CONFIG_ARM64_BTI=y` on `arm64`. |
| `CONFIG_KSTACK_ERASE` | `y` | `n` | Requires `CONFIG_GCC_PLUGINS` host plugin headers or Clang sancov stack-depth callbacks not present in standard cross-GCC packages; stack data lifetime is bounded by `CONFIG_INIT_STACK_ALL_ZERO=y`, `CONFIG_ZERO_CALL_USED_REGS=y`, and `CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT=y`. |
| `CONFIG_RESET_ATTACK_MITIGATION` | `y` | `n` | UEFI `MemoryOverwriteRequest` feature requiring `CONFIG_EFI`; Echo units boot raw kernel images via stock MediaTek Little Kernel (LK) without UEFI. |
| `CONFIG_EFI_DISABLE_PCI_DMA` | `y` | `n` | Requires `CONFIG_EFI` and `CONFIG_PCI`; MediaTek Echo boards have neither UEFI firmware nor a PCIe bus. |
| `CONFIG_RANDOMIZE_MEMORY` | `y` | `n` | `x86_64`/`s390`/`riscv` Kconfig symbol not defined on `arm` or `arm64`; `arm64` covers kernel and linear-map randomization under `CONFIG_RANDOMIZE_BASE=y`. |

Per-board baselines may additionally document `CONFIG_COMPAT_VDSO=y` on `arm64` (where, unlike x86,
the 32-bit compat vDSO is ASLR-randomized and accelerates `clock_gettime` for TECHO5's 32-bit ARMv7
userland) and `CONFIG_UBSAN_TRAP=n` (keeping `CONFIG_UBSAN=y` and `CONFIG_UBSAN_BOUNDS=y` in report
mode so any bounds warning logs cleanly without panicking a headless unit).

Known physical-access boundary: Echo boot chains remain unlocked via `kaeru`, so physical access
with the unit in hand is out of scope (`docs/security.md` and `docs/mainline-plan.md` Rule 1).

## Boot image formats across boards

`bootimg.py` covers both Android boot image layouts used by MediaTek Little Kernel (LK) bootloaders
on Echo devices:

1. **Android boot image v1, plain `Image.gz + DTB`** (`header_version=1`, no MediaTek part header):
   used on MT8183 (`athena`) and newer MT8512/MT8519 bootloaders (`brownie`, `cannoli`).
2. **Android boot image v0, 512-byte MediaTek `"KERNEL"` header**
   (`header_version=0, mtk_kernel_hdr=True`, plain gzipped cpio ramdisk): used on MT8163 (`rook`,
   `checkers`, `cronos`, `crown`) and MT8516 (`donut`, `cupcake`), where LK strips the 512-byte
   `0x58881688` `"KERNEL"` header before decompressing the kernel and scanning for appended FDTs
   (`0xd00dfeed`). Passing multiple DTBs appends all board DTBs so a single family image can boot
   multiple hardware revisions.

## Flash write impact (`docs/mainline-plan.md` Rule 8)

`hardening.config` and `hardening-baseline-common.json` enforce `CONFIG_EXT4_FS=y`,
`CONFIG_TMPFS=y`, `CONFIG_SWAP=y`, `CONFIG_ZRAM=y`, `# CONFIG_ZRAM_WRITEBACK is not set`,
`# CONFIG_PSTORE_BLK is not set`, and `CONFIG_MMC_BLOCK=y` (`/sys/block/mmcblk0/stat`). These
helpers add **0 MB/day** of runtime eMMC writes against TECHO5's 35 MB/day baseline.
