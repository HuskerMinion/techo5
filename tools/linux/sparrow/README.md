# TECHO5 on the Lenovo Smart Clock (1st gen, sparrow)

The Lenovo Smart Clock (CD-24501F) is a 4 inch Android Things clock: a MediaTek MT8167 (four
Cortex-A35 cores, 1 GB), a 480x800 portrait panel, two microphones behind a TLV320 ADC, a
speaker behind a TAS5805M amplifier, volume keys, a microphone switch and an LTR-578 light sensor.
TECHO5 runs on it with the Show build (`layout.Sparrow`, from the device tree) on Lenovo's own
stock 64-bit 4.4.95 kernel, which stays in `boot_a`; the root filesystem is 32-bit.

Status: board hooks upstream (#990), two root filesystem slots in `system_a` upstream (#1055), as on
the Echo Show 8 2nd gen (`../athena`), tested on two units by two people: first boot, an update into
the other slot, a failed trial falling back, a power cut during a trial, rescue on request, and no
good slot. The installer, `tools/install-sparrow.py`, is in
[docs/install-sparrow.md](../../../docs/install-sparrow.md); run on two clocks so far.

## How it boots

Lenovo's bootloader (unlocked) starts `boot_a`, whose kernel gets its root from the `dm=` line in
`vbmeta_a`. Stock, that line is a dm-verity table over `system_a`, so `system_a` is read-only and
any change to it needs a new hash tree and vbmeta. The installer writes `vbmeta_a` once, with the
verity table swapped for a linear one over the same sectors, read-write:

```
dm="1 vroot none rw 1,0 1031864 linear PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 0" root=/dev/dm-0
```

padded with spaces to the stock line's length, flags 0. The kernel mounts `/dev/dm-0`, a plain map
of `system_a`, read-only as `/` (no initramfs) and runs `/init`. Nothing else in vbmeta changes,
and updates never touch it again.

Setting `HASHTREE_DISABLED` instead (flags 1, which makes libavb use the stock
`root=PARTUUID=…` line) does not boot on this unit: slot A used all its tries and was marked
unbootable. `fastboot set_active a` resets the tries after the stock vbmeta is back.

So `system_a` is the slot store, laid out as slotctl keeps it, and `init` here is its `/init`:

| Path | What |
| --- | --- |
| `/init`, `/bin/busybox.static` | this directory's `init`, PID 1 |
| `/bin`, `/lib`, `/usr` | Alpine rescue environment (dropbear, wpa_supplicant, e2fsprogs), never updated |
| `/.techo5-store` | `board=sparrow`: slotctl installs only a sparrow rootfs |
| `/active`, `/slots/a`, `/slots/b`, `/slots/<x>.state` | the slots |
| `/lenovo` | the unit's own Lenovo files (below), never in a release |

`init` mounts userdata (TECHO5's directory `userdata/techo5-linux` as `/data`) and `vendor_a`
read-only at `/vendor`, sets up the speaker route, the amplifier and the microphone ADC from
`/lenovo`, binds a minimal USB gadget so the OTG port watches for a stick, then picks a slot with
`slotctl next` and pivots into it; the store appears at `/store` in the slot. The first boot grows
the store to fill dm-0 (`slotctl grow /dev/dm-0`). The AVB unlock can leave userdata all zeros (the
second tested unit); `init` then makes an ext4 filesystem on it, with the store's features, so
settings and the saved network survive a reboot. A userdata with anything in its first 4 MiB is
never formatted, except one that starts with the installer's archive: a tar archive (at most 4 MiB)
that `tools/install-sparrow.py` writes over Android's filesystem. `init` unpacks it first: `settings/`
(name, Wi-Fi, Home Assistant key, SSH key, as the other boards' installers write them) goes to `/data`,
and `lenovo/`, the unit's own files, waits on the new userdata until the store has been checked and
then goes into `/lenovo`. The release's image has an empty `/lenovo`.

Lenovo's bootloader keeps libavb's A/B record at byte 2048 of `misc` and counts each boot of slot a
down from 7 until something marks the slot successful; at 0 it marks slot a unbootable and the
clock falls to fastboot. Android's `boot_control` used to set that flag. `init` now does, as its
first step after mounting `/dev` (`sparrow_ab_good`: successful = 1, tries = 0, CRC-32 rewritten;
it refuses a record whose magic or CRC is wrong and never touches slot b). Slot fallback after that
is `slotctl`'s, inside the store. A clock that already ran out of tries is reset from fastboot with
`fastboot set_active a`.

## Rescue

A slot that cannot start at all (no `/sbin/init`) is marked bad and the other slot, if good, boots
instead; with no good slot to fall back to, its state is left alone. The store has no journal, so `init`
checks it with `e2fsck -p` at every boot while it is still read-only, before anything writes it, and
reboots onto the repaired filesystem when that fixed something (a store fixed two boots running, one fixed while userdata is not mounted, or
one it cannot fix, goes to rescue and is not written). `init` also sets `kernel.panic` to 5 s, since
Lenovo's command line has no `panic=`: a slot whose init cannot run reboots and uses up its try. No good slot, or `slotctl rescue`, leaves the clock on the store root. The
clock has no USB gadget port toward a computer (its one USB-A port is a host port, and a computer's
cable back-feeds it), so rescue is Wi-Fi with the saved network and SSH with a key: the store's own
(`mkstore.sh -k`, bench images) or `techo5-rescue/authorized_keys` on a FAT USB stick in the port at
boot. The backlight blinks twice every 3 seconds while rescue runs. Below all of this, Vol+ at power
on (USB cable to the computer first) gives the bootloader's fastboot, which no update touches.

## The unit's own files

`unit-files.sh <stock system_a> <oem_a> <outdir>` takes them from the unit's partitions as read
before anything is written:

| File | From |
| --- | --- |
| `modules/wlan_drv_gen4_mt7668.ko` | stock `system_a`, the build that goes with `boot_a`'s kernel (`system_b`'s differs) |
| `modules/btmtksdio.ko` | the same `system_a`: the chip's Bluetooth half; without it the clock runs without Bluetooth |
| `amp_hiz.bin`, `amp_init.bin`, `mic_init.bin` | Lenovo's OEM app on `oem_a`, through `oem-tables.py` (11, 1666 and 46 register writes) |
| `silence.wav` | made here: the amplifier wants I2S clocks running while its tables go in |

The Wi-Fi firmware and `mixer_paths_0.xml` stay on `vendor_a`, mounted as they are. `i2cseq.c`
plays a table over I2C as the OEM app does.

## Bluetooth

The stock kernel has no Bluetooth stack, only MediaTek's driver for the chip's Bluetooth half
(`btmtksdio.ko`, `/dev/stpbt`). `build-bt-modules.sh` builds the stack for it as modules, as the Echo
Dot 3's; `rootfs-from-release.sh` puts them in `/lib/modules/4.4.95+` from
`build/sparrow-bt-modules`, and `t5_bt_stack_modules` loads them once `wlan0` is up. `btbridge` then
puts the chip behind `hci0`.

This kernel has MODVERSIONS, so a module loads only if every symbol it imports has the kernel's own
version. Two stock kernels are known, both 4.4.95+, and 135 of the 244 versions listed for the modules differ
between them, so each has a set of its own:

| Set | Kernel built (`/proc/version`) | Patches in `bt-modules/` | Loaded on a clock |
| --- | --- | --- | --- |
| `2020` | Dec 13 06:40:10 UTC 2020 | `all-vmacache-seqnum-64bit.patch` | yes |
| `2021` | Oct 5 18:35:18 UTC 2021 | the same, and `2021-inode-i-sequence.patch` | not yet, only checked |

`device.conf` picks the set by that date. On any other kernel nothing loads, and the log says
`bt: no bluetooth.ko in /lib/modules/4.4.95+/unknown-kernel/extra`.

Lenovo's published source is older than both kernels: with the clock's configuration and these patches every
version agrees, and the build stops if one does not (`check-modules.py`, against
`bt-modules/stock-symvers-<set>.txt`, read from the two boot images). The Bluetooth code
itself is CIP's 4.4 tree's, which still gets security fixes, as on the Dot 3s. The kernel is 64-bit,
the root filesystem 32-bit.

## Building

`tools/install-sparrow.py` builds the image itself (releases carry no Smart Clock image yet), on Linux or
in WSL (`--build-only` builds it alone): the release's Show root filesystem (`arm`), made the clock's
by `rootfs-from-release.sh` (this directory's `overlay/` and busybox-extras, what `deploy-rootfs.sh`
adds for this board), then `mkstore.sh -u none -k none`. Its inputs come from `tools/fetch-inputs.py
--device show` and `build-inputs.sh` (tinymix and tinyplay from tinyalsa 1.1.1 and `i2cseq`, static
armv7, built in Alpine's armv7 base under qemu, no cross compiler). By hand:

`mkstore.sh -r <rootfs.tar.gz> -u <unit files> -k none -o system_a.img -V <vbmeta_a.img>` (dm-0's size comes from the unit's vbmeta), or `-u none` without `-V` for the release's image (no Lenovo files, sized within the stock 1031864 sectors), with a rootfs from
`deploy-rootfs.sh --out` and `DEVICE_OVERLAY=tools/linux/sparrow/overlay`, as athena's. Beyond
athena's inputs it takes `inputs/sparrow/tinymix`, `tinyplay` (tinyalsa 1.1.1, static armv7: newer
tinyalsa fails with EBADFD on this kernel) and `i2cseq` (static armv7). The image carries the
unit's Lenovo files, so it is that unit's alone and never published (the `-u none` image carries none).

Flashing (fastboot, Vol+ at power on): `system_a` with the image (fastboot makes it sparse), and once
`vbmeta_a` with the linear table. The store image must stay within dm-0's 1031864 sectors.
