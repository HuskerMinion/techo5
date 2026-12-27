# Smart Display 8 details

The Lenovo Smart Display 8 (SD-8501F, `amber`) runs TECHO5's Show build, on TECHO5's mainline 7.1 kernel.
The hardware notes, what `/init` sets up and how the parts are built and flashed are in
[tools/linux/amber/README.md](../tools/linux/amber/README.md).

## How the unit is laid out

TECHO5 writes two of Lenovo's A/B partitions and reads a few more. Every other partition stays as it came,
and slot B keeps Lenovo's Android Things.

| Partition | What it holds |
| --- | --- |
| `boot_a` | lk2nd in its first 512 KiB, then the unit's own boot image as it was. Flashed once. |
| `system_a` | TECHO5's slot store, 512 MiB: `/init`, the rescue environment, the mainline kernel and device tree in `/extlinux`, and two slots. |
| `userdata` | TECHO5 keeps everything in one folder there, `techo5-linux`, which it sees as `/data`. |
| `modem_a`, `bluetooth_a` | Read at every start, never written: the firmware for Wi-Fi, the audio DSP and Bluetooth. |

## How it starts

Lenovo's boot loader (aboot) starts lk2nd from `boot_a`. lk2nd draws the TECHO5 logo and starts the mainline
kernel named in the store's `/extlinux/extlinux.conf`. Without that file it starts the boot image behind
itself instead, which doesn't run TECHO5.

aboot reads `boot_a` by the sizes its header declares, and turns the slot down unless they add up to exactly
the size `vbmeta_a` records for `boot`. That size differs between units, so `pack.py` reads it from the
unit's own `vbmeta_a`. A slot aboot turns down is marked unbootable, and the unit starts Android Things from
slot B.

The slot flags (active, successful, retries) live in the partition table's entries, as aboot keeps them.
Flashing `boot_a` clears slot A's "successful". `/init` sets it again with `abmark` at every start where it's
missing, in the main partition table and in the copy at the end of the disk, as aboot does. It leaves alone
the third, stale copy that the main header points to, in the middle of the disk.

## How updates work

An update is a root filesystem built for this board (`arm-amber`). It goes into the store's other slot on
trial, and it's kept once the daemon has run for five minutes with a network. If it doesn't settle, the unit
starts the old slot again. The kernel, its device tree and lk2nd aren't part of a slot: they stay as flashed.

## Updating by hand

For a root filesystem you built, with SSH on:

```
HOST=<unit> DEVICE_OVERLAY=tools/linux/amber/overlay EXTRA_PACKAGES=busybox-extras \
  bash tools/linux/deploy-rootfs.sh --install --reboot
```

or, with the tarball already made:

```
scp -O rootfs.tar.gz root@<unit>:/data/techo5-linux/
ssh root@<unit> 'PATH=/usr/local/sbin:$PATH; slotctl install /data/techo5-linux/rootfs.tar.gz && reboot'
```

`userdata` is shared with Android's leftovers and fills up. Delete old tarballs from `/data/techo5-linux`.

SSH needs one of these: a key in the image (`mkstore.sh -k`), or a key sent from Home Assistant with
`ssh_keys`.

## A new kernel

A new kernel or device tree goes into the store by hand. The store is mounted read-only at `/store`:

```
ssh root@<unit> 'mount -o remount,rw /store && cd /store/extlinux/mainline &&
  cp Image.gz Image-prev.gz && cp amber.dtb amber-prev.dtb'
scp -O vmlinuz root@<unit>:/store/extlinux/mainline/Image.gz
scp -O apq8053-lenovo-sd-8501f.dtb root@<unit>:/store/extlinux/mainline/amber.dtb
ssh root@<unit> 'sync; mount -o remount,ro /store; reboot'
```

lk2nd has no menu to fall back to the previous kernel. If the new one doesn't come up, flash `system_a` again
from Lenovo's fastboot.

## Firmware

The image carries no firmware of Lenovo's or Qualcomm's. Everything comes from your unit. The Wi-Fi, audio
DSP and Bluetooth firmware is read at every start from `modem_a` and `bluetooth_a`, which stay where they
are. The GPU's firmware comes from the unit's Android system image, and the speaker's tuning from Lenovo's
app on its stock `oem` partition (`unit-files.sh`, `amp-table.py`). An image built for one unit with
`mkstore.sh -u` carries them in the store (`/lenovo`), and is never published.
