# MediaTek MT7668 SDIO Wi-Fi driver for mainline Linux 6.18 LTS

Hardened out-of-tree port of Amazon's GPL MediaTek MT7668 (gen4) SDIO Wi-Fi driver
(`mt76x8_wlan.ko`, SDIO ID `037a:7608`) to mainline Linux 6.18 LTS for both **32-bit `arm`** and
**64-bit `arm64`**, built warning-free with `-Werror` and the target kernel's full hardening flags,
with **WPA3-SAE (`MT76X8_WPA3=1`) enabled by default**.

Bluetooth on the MT7668 combo chip is driven by mainline Linux's in-tree `btmtksdio` driver on 6.18
(not Amazon's 4.x `mt76x8_bt.ko` STP driver), so only the Wi-Fi module is built here.

## Supported boards

| Board | Device | SoC | Kernel arch |
| --- | --- | --- | --- |
| `checkers` | Echo Show 5 (1st gen) | MT8163 | `arm` or `arm64` |
| `cronos` | Echo Show 5 (2nd gen) | MT8163 | `arm` or `arm64` |
| `crown` | Echo Show 8 (1st gen) | MT8163 | `arm` or `arm64` |
| `donut` | Echo Dot (3rd gen) | MT8516 | `arm64` |
| `cupcake` | Echo Dot (3rd gen, with clock) | MT8516 | `arm64` |

## Upstream GPL source & firmware

- **Driver source** (never downloaded automatically; unpack locally from Amazon's source notices):
  Amazon Echo Show 5 (2nd gen) Fire OS `6.5.7.1` GPL release (`2025-11-12`), `platform.tar`
  SHA-256 `95dc917e6bf1d30e74d88371079c8769fe99e5ea59967177954c2e9351f03b7f`, subtree
  `vendor/amazon/wlan/mediatek/driver/mt76x8` (dual `GPL-2.0 OR BSD-3-Clause`).
  The Echo Show 5 (1st gen) `6.5.7.1` tarball (`40fd2b4e099d5d3b92754342e92ab21ff484a43c2b04cfc9a96368bef48fd786`)
  and Echo Show 8 (1st gen) `6.5.7.1` tarball carry the same MediaTek gen4 driver tree plus
  `config/checkers.config` and `config/crown.config`.
- **Firmware**: `WIFI_RAM_CODE_MT7668.bin`, `WIFI_RAM_CODE2_SDIO_MT7668.bin`, and
  `mt7668_patch_e2_hdr.bin` (plus optional per-board `wifi.cfg` / `TxPwrLimit_MT76x8.dat`) are read
  from each unit's own stock Fire OS partition during installation and are never redistributed in
  this repository.

## Building

Build the target Linux 6.18.56 kernel tree (`$KOUT`) including `make modules` so
`$KOUT/include/config/kernel.release` and `$KOUT/Module.symvers` exist (note: when the board kernel
sets `CONFIG_CFG80211=m`, such as `mt8516_defconfig`, install `cfg80211.ko` from `$KOUT` alongside
`mt76x8_wlan.ko` or load `cfg80211` before `mt76x8_wlan`), then run:

```sh
BOARD=donut ARCH=arm64 \
  KOUT=/path/to/kout-mt8516 \
  AMZSRC=/path/to/unpacked/p \
  AMZ_TARBALL=Echo_Show_5_2nd_Gen_src-6.5.7.1-20251112.tar.bz2 \
  tools/linux/mainline/mt7668/build-modules.sh -o /path/to/modout -t /path/to/modules.tar.gz
```

For a 32-bit `arm` kernel (`ARCH=arm`, `CROSS_COMPILE=arm-linux-gnueabihf-`):

```sh
BOARD=checkers ARCH=arm \
  KOUT=/path/to/kout-arm \
  AMZSRC=/path/to/unpacked/p \
  AMZ_TARBALL=Echo_Show_5_2nd_Gen_src-6.5.7.1-20251112.tar.bz2 \
  tools/linux/mainline/mt7668/build-modules.sh -o /path/to/modout
```

Optional environment variables:

- `ARCH`: `arm` or `arm64` (auto-detected from `$KOUT/.config` if unset).
- `WIFI_CONFIG`: path to a board `.config` file. Defaults to `$AMZSRC/.../config/<board>.config`
  (`checkers.config` for `cronos`) when present, falling back to `mt7668-mainline.config`. Mainline
  safety overrides (`CONFIG_MTK_COMBO_WIFI_HIF = sdio`, `CFG_SUPPORT_DEBUG_FS=0`,
  `MTK_MET_PROFILING_SUPPORT=no`, `MTK_MET_TAG_SUPPORT=no`, `CFG_GET_TEMPURATURE=n`) are appended
  automatically so unmodified 4.x board configs also build cleanly on 6.18.
- `MT76X8_WPA3`: `1` (default, enables `CONFIG_MTK_WPA3_SUPPORT=y` and maps `sae_data` to
  `auth_data` so WPA3-SAE and 802.11w PMF work alongside WPA2/open per Rule 11) or `0` (forces
  `CONFIG_MTK_WPA3_SUPPORT=n`).
- `MODULE_NAME`: defaults to `mt76x8_wlan` (matching `t5_module` in `tools/linux/techo5-lib.sh`).

Output under `-o <modules dir>`:

- `lib/modules/<release>/extra/<board>/mt76x8_wlan.ko` (built with `$KOUT`'s hardening flags and
  `-Werror`, scanned for world-writable nodes, stripped with `--strip-unneeded`, checked for
  matching `vermagic` and architecture, checked for zero `kernel_write`/`vfs_write` imports, and
  checked for zero leaked build-host paths)
- `lib/modules/<release>/extra/<board>/mt76x8_wlan.manifest` (hashes of source, config, patches,
  active kernel hardening options, and resulting `.ko`)

## Patch stack & credits

Applied in order by `build-modules.sh` with `patch -p1 --fuzz=0` onto a temporary copy of `AMZSRC`:

| Patch | Origin & summary |
| --- | --- |
| `0001-wifi-mt7668-fix-amazon-source-scrub-and-memset-sizes.patch` | **TECHO5**: restores DFS `radar` identifiers that Amazon's source scrub replaced with `abd123` in `os/linux/gl_wext_priv.c`, and fixes three `kalMemSet(apcArgv, 0, WLAN_CFG_ARGV_MAX)` element-count bugs in `common/wlan_lib.c` to use `sizeof(apcArgv)`. |
| `0002-wifi-mt7668-port-sdio-driver-to-mainline-linux-6.18.patch` | **Adapted from [lidar-mainline](https://github.com/LeagueRaINi/lidar-mainline)** (LeagueRaINi, commit `b4632ac02a9efc5a4104a2ab6a8ace1bf483d90e`, `GPL-2.0 OR BSD-3-Clause`) **and [Pinna](https://github.com/elsbrock/pinna)** (Simon Elsbrock, commit `d04dd15a3990ac89e23c8c86a8ba8388a437c607`, patch `0111`, `GPL-2.0`), **extended by TECHO5 for 6.18 WPA3-SAE**: SDIO-only out-of-tree Makefile keeping `-Werror`, `mmc_hw_reset()` chip reset coexisting with `btmtksdio`, DT `of_get_mac_address()` lookup, 6.18 timer/VFS/netdev/cfg80211 API updates, `gl_cfg80211_compat.{c,h}` wrappers for Linux 6.18 (`< 7.1` netdev key/station callbacks and `< 7.3` driver-assigned `remain_on_channel`/`mgmt_tx` cookies), and 6.18 `CFG_SUPPORT_CFG80211_AUTH` updates (`cfg80211_rx_assoc_resp_data`, `cfg80211_assoc_failure`, 4-argument `cfg80211_tx_mlme_mgmt`, `wiphy_lock()`, `wdev->links[0].client.current_bss`). |
| `0003-wifi-mt7668-fix-warnings-for-werror-on-arm-and-arm64.patch` | **TECHO5**: fixes all GCC 15 / Linux 6.18 `-Werror` warnings across `arm` and `arm64`, including an 802.11w AP SA Query timer callback signature mismatch (`rsnApStartSaQueryTimer` 3-arg cast to 2-arg `PFN_MGMT_TIMEOUT_FUNC`), an `OP_MODE_P2P_DEVICE` vs `BSS_TYPE_P2P_DEVICE` enum bug in `p2p_role_fsm.c`, `WIFI_EVENT_T::aucBuffer[]` flexible array member, `wlanCfgSetChip` `kalStrnCpy` source bound, overlapping `snprintf` buffer in `priv_driver_noise_histogram`, dead by-value `MAP_CHANNEL_ID_TO_KHZ` removal, `do {} while (0)` disabled debug/wake-lock macros, misleading indentation, `fallthrough;` attributes, missing self-header includes, and `static` markings on file-local functions. |
| `0004-wifi-mt7668-harden-ioctl-ie-bounds-and-disable-vfs-writes.patch` | **TECHO5**: enforces `capable(CAP_NET_ADMIN)` on `wlanDoIOCTL`, `p2pDoIOCTL`, `priv_support_driver_cmd`, and `android_private_support_driver_cmd`; bounds `copy_from_user`/`copy_to_user` in `priv_support_driver_cmd` to `wrqin->u.data.length` with an extra trailing NUL byte (`PRIV_CMD_SIZE + 1` / `total_len + 1`); clamps `COPY_SSID` destination length to `ELEM_MAX_LEN_SSID` (32) and bounds-checks `req->bss->ies` under `rcu_read_lock()` into a function-scope stack buffer in `mtk_cfg80211_auth`; widens `ucAuthDataLen` from 8-bit `BOOLEAN` to `UINT_16` for WPA3-SAE frames > 255 B; adds `-fstrict-flex-arrays=1` and `DECLARE_FLEX_ARRAY` so legacy `[0]`/`[1]` trailing arrays compile and run cleanly under `CONFIG_FORTIFY_SOURCE` + `CONFIG_UBSAN_BOUNDS` / `CONFIG_UBSAN_TRAP`; disables all in-kernel `kernel_write` / VFS file creation paths (returning `(UINT_32)-1` from `kalCheckPath`/`kalTrunkPath`); and tightens inactive `gl_proc.c` modes to `0600`. |
| `0005-wifi-mt7668-fix-6.18-wiphy-lock-sdio-reset-and-refcount-races.patch` | **TECHO5**: defers `cfg80211_ch_switch_notify()` in `kalIndicateChannelSwitch()` and `p2pFuncDfsSwitchCh()` to `wiphy_work_queue()` (with `dev_hold()`/`dev_put()`, `wiphy_work_flush()` on teardown, and `!wdev->connected` / `NULL` `links[0].client.current_bss` guards under `wiphy_lock`) so `lockdep_assert_wiphy()` holds without deadlocking `main_thread` or tripping `WARN_ON` on racing disconnects; hardens SDIO whole-chip reset (`gl_rst.c`, `sdio.c`) with `device_attach() <= 0` failure cleanup, `get_device()`/`put_device()` lifetime on `rst_data.func`, `device_for_each_child(&card->dev, ...)` sibling collection, sibling `mutex_lock_nested` + `device_lock(&func->dev)` held across state checks and `mmc_hw_reset()` (re-locking and re-verifying after `device_release_driver()` with task-scoped `prSelfUnbindTask`), `u4RstGen`/`u4WorkGen` reset generation tracking under `rst_mutex` (preventing stale `glResetWork` runs from resetting a rebound driver or clearing a newer reset's state in `out_clear`), `glResetOnProbeFail()` preserving cold-boot `RST_PROBE_FAIL` retries up to `PROBE_CHIP_RESET_LIMIT` without runtime re-probe loops, conditional `if (fgWasResetting) glResetDone()` on probe success, `schedule_work(&rst_work)` strictly under `rst_mutex`, and `glResetUninit()` both before `pfRemove()` and again after `sdio_unregister_driver()` as a backstop; rejects post-halt `mtk_cfg80211_assoc()` requests before `cfg80211_ref_bss()` and releases `cfg80211_ref_bss()` on all `mtk_cfg80211_assoc()` error exits; guards negative `kernel_read()` returns in `kalFileRead()`/`kalReadToFile()`; and refcounts `pDev` across `wdev_lock_workq` items without `pFrameBuf` leaks while taking `wiphy_lock` before reading/clearing `rConnSettings.bss` and reporting `cfg80211_assoc_failure()` on teardown so `cfg80211` core's BSS hold and reference are never left pinned or double-unheld. |

## Security & flash write impact (`Rules 11 and 12`)

- **No procfs, debugfs, or sysfs attack surface**: `gl_proc.c`, `amazon_wifi_temp_sensor.c`, MET
  profiling, and debugfs are excluded from the build, `module_param_named(sta/p2p/ap, ..., 0)`
  exposes no `/sys/module/mt76x8_wlan/parameters/*` files, and all `ndo_siocdevprivate` ioctls
  require `CAP_NET_ADMIN`.
- **Zero flash writes**: `mt76x8_wlan.ko` imports neither `kernel_write` nor `vfs_write` (enforced
  at build time by `build-modules.sh`), adding **0 MB/day** of eMMC writes against TECHO5's
  35 MB/day baseline.
