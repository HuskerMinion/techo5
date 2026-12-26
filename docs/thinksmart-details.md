# ThinkSmart View details

The rest of [Putting TECHO5 on a Lenovo ThinkSmart View](install-thinksmart.md).

- [How the unit is laid out](#how-the-unit-is-laid-out)
- [How updates work](#how-updates-work)
- [Updating by hand](#updating-by-hand)
- [Building your own image](#building-your-own-image)
- [A unit set up by hand](#a-unit-set-up-by-hand)
- [Firmware](#firmware)

## How the unit is laid out

The installer keeps every one of Lenovo's partitions where it is. lk2nd goes into `boot`. Android's
`userdata` becomes TECHO5's `system` (2.24 GiB: lk2nd's boot files and the slot store) and `techo5-data`
(the rest). Android's own `system` is renamed `android-system`, with its contents untouched.

The first start formats `techo5-data`.

## How updates work

Every release since v1.6.72 carries this board's root filesystem (`arm-thinksmart` in the signed manifest).
An update goes into the other slot on trial, and it's kept once the daemon has run for five minutes with a
network.

Each root filesystem carries its own kernel, so the kernel is on trial too. The unit restarts once into the
new kernel from the `recovery` partition. If the trial settles, the kernel moves to where lk2nd starts it
every time, which takes one more restart. If it doesn't, the unit restarts back into the old slot with its
own kernel. The new one gets two more tries, and then the unit gives up on it.

`lk2nd-ab status` on the unit says where it stands.

An update replaces a slot, not the boot layer (`lk2nd-ab` and the rest of the store's `init`). A newer boot
layer comes only from installing again with an image that has it.

## Updating by hand

For a root filesystem you built:

```
scp -O rootfs.tar.gz root@<unit>:/data/techo5-linux/
ssh root@<unit> 'PATH=/usr/local/sbin:$PATH; slotctl install /data/techo5-linux/rootfs.tar.gz && reboot'
```

SSH needs one of these: `--ssh-key` at install time, a key sent from Home Assistant with `ssh_keys`, or a
bench image built with `mkstore.sh -k <authorized_keys>`.

## Building your own image

You don't need this to install. It takes Linux or WSL on x86_64, with:

- what [building.md](building.md) asks for to build a root filesystem;
- the kernel's compilers ([tools/linux/thinksmart/kernel](../tools/linux/thinksmart/kernel/README.md#building));
- an `arm-none-eabi` GCC for lk2nd (Debian and Ubuntu: `gcc-arm-none-eabi`).

`deploy-rootfs.sh` also needs the helper programs it names in `bin/` first. Then:

```
tools/linux/thinksmart/kernel/build.sh
K=~/techo5-thinksmart-kbuild/out
DEVICE_OVERLAY=tools/linux/thinksmart/overlay KERNEL_IMAGE=$K/boot-thinksmart.img \
	tools/linux/deploy-rootfs.sh --out rootfs.tar.gz
tools/linux/thinksmart/mkstore.sh -r rootfs.tar.gz -k none -S 2048 -o store.img
tools/linux/thinksmart/mkimage.sh -K $K -s store.img -o system.img
tools/linux/thinksmart/lk2nd/build.sh
```

`KERNEL_IMAGE` puts the kernel in the root filesystem, which is how a later one reaches the unit.

Before going on, check that every file in the root filesystem belongs to root:

```
tar -tzvf rootfs.tar.gz | awk '{print $2}' | sort | uniq -c
```

One built outside the user namespace `deploy-rootfs.sh` uses kept the builder's own files, and its SSH server
refused every key.

The stock boot loader starts only a signed lk2nd without an appended QCDT, which is what `lk2nd/build.sh`
builds. lk2nd's own release images crash it to a black screen, and the installer refuses them.

Then install, with the unit in EDL:

```
python3 tools/install-thinksmart.py --system system.img \
	--lk2nd ~/techo5-thinksmart-lk2nd/out/lk2nd-thinksmart.img --name Office --wifi MyNetwork
```

WSL can build the image, but don't install from it.

## A unit set up by hand

This is for a unit that already runs Linux by way of m0s4ik/thinksmart-view-debian (rickx's lk2nd and a
`system` partition grown over `userdata`). It takes the image by hand.

1. On the unit, as root, run `tools/linux/thinksmart/repartition.sh` to see the table it would write. Then
   `repartition.sh --write` writes it. `system` becomes the image's size and the rest becomes `techo5-data`.
   What ran from `system` won't boot after this.
2. Put it in EDL, then `edl w system system.img` and `edl reset`.

The first start formats `techo5-data`. To go back to another system in `system`, write the old table back
first. `repartition.sh` keeps it.

## Firmware

The image carries only firmware that may be passed on, with its license beside it: the GPU's microcode from
linux-firmware (`LICENSE.qcom`, `NOTICE.qcom`) and the Wi-Fi regulatory database from wireless-regdb (ISC).
See [tools/linux/thinksmart/firmware-licenses](../tools/linux/thinksmart/firmware-licenses/README.md).

The rest comes from your unit only. The Wi-Fi, Bluetooth and audio firmware and the GPU's zap shader are made
at every start from the unit's own modem and vendor partitions, which stay where they are. The speaker's
tuning is taken from the stock kernel during the install, into the backup folder, and goes back onto that
unit only.
