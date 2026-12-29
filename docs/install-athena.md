# Putting TECHO5 on an Echo Show 8 2nd gen

This page is for the 2021 Echo Show 8, 2nd gen: model **A8H3N2**, codename `athena`. The 1st gen (label
C7H6N3) looks almost the same but installs [another way](install.md). Go by the model number on the label.

This one has no LineageOS. TECHO5 brings its own Linux kernel and replaces Fire OS. You unlock the Show
once, then one command does the rest from TWRP.

The real risks:

- Unlocking uses a bootloader exploit. If something goes wrong it can brick the unit, so use one you can
  live without, and don't pull the power or USB cable while anything is being written.
- **Never write `tee1`, `lk` or the preloader, not even from a backup.** The unlock lives there, and
  writing them bricks the unit. The installer makes one small exception itself: it puts the TECHO5 boot
  logo into a logo slot in `lk`, only over the exact `lk` the logo was made for. `--amazon-logo` skips it.
- Amazon built this model with several screens. Only three are tested with TECHO5's kernel. The installer
  checks yours before it writes anything ([Which screen](#which-screen)).

## What you'll need

- The Show and its power adapter.
- A USB cable that carries data.
- A computer with Python 3, `git` and `adb`.
  [Getting started](getting-started.md#set-up-your-computer-once) has the one-time setup.
- About 4 GB free for the backup.
- Home Assistant with the ESPHome integration. It's built in.

## Step 1: Unlock it

### Before you unlock

**Keep the Show off Wi-Fi.** After a factory reset, stop at the Wi-Fi screen. On a network, Fire OS can
update itself to a version the unlock doesn't support.

The XDA thread says which versions are supported. To see which one you have:

- **Already set up:** look in Settings → Device Options → About.
- **Factory reset:** the unlock tool prints it soon after it connects, for example
  `Fire OS 7.5.6.4 (PS7564/4315)`.

The tool doesn't wait for you after that. In one user's log it started writing about 30 seconds later. If
your version isn't supported, press Ctrl+C right away. Once you see `Flashing`, don't interrupt it or
unplug anything.

### The unlock

The unlock isn't my work. It's saiyaku-athena and kaeru, by R0rt1z2 with bengris32 and FieryFlames
(jackmthws), with thanks to nuno407 for the META mode idea. Follow the XDA thread:
[[UNLOCK][ROOT][TWRP][UNBRICK] Amazon Echo Show 8 2nd Gen - 2021 (athena)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-2nd-gen-2021-athena.4804958/).

The unlock can take several tries. That's normal. When it's done, the unit has TWRP in `recovery`.

| Fire OS | What we know |
| --- | --- |
| 7080 (PS7574.1.7080N) | The unlock was tested on it. |
| 7082 | The unlock works and the installer takes it. No full install reported yet ([#263](https://github.com/HuskerMinion/techo5/issues/263)). |
| PS7571/5131 | A working install was reported ([techo5-athena#11](https://github.com/HuskerMinion/techo5-athena/issues/11)). |
| PS75751/7809 | Users report the unlock and a full install ([techo5-athena#6](https://github.com/HuskerMinion/techo5-athena/issues/6)). |
| 7860 | One user reports the unlock working, without details. Others haven't got it to work yet (same issue). |

If the installer doesn't know your version, see
[A Fire OS version the installer doesn't know](#a-fire-os-version-the-installer-doesnt-know).

## Step 2: Get TECHO5

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
```

Run every command on this page from that folder. On Windows, type `python` where it says `python3`.

## Step 3: Check the unit

Hold Volume Up while the Show powers on to start TWRP. Plug in USB. `adb devices` should list it as
`recovery`.

```
python3 tools/install-athena.py --dry-run
```

It checks the unit, the screen, the images and the speaker tuning, and writes nothing to the unit.

## Step 4: Install

```
python3 tools/install-athena.py --name Kitchen --wifi MyNetwork
```

| Option | What it does |
| --- | --- |
| `--name` | The name in Home Assistant. Left out, a unit that has one keeps it; otherwise it asks. |
| `--wifi` | Your network. It asks for the passphrase. Left out, the unit takes what Fire OS saved, or you pick one on its screen. |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Optional. Your SSH public key, if you have one. It also turns SSH on, on a first install. |

It takes the images from the latest release and checks them against the release's signed manifest. It
backs up the unit, then asks you to type `ERASE`. Nothing is written before that. Writing is silent and
takes a few minutes.

**Keep the `backups` folder.** It is your way back to Fire OS, the speaker tuning comes from it, and your
Home Assistant key is in it. Keep it private.

Other ways to install: [for someone else](athena-details.md#giving-it-to-someone-else),
[letting Home Assistant add it](athena-details.md#letting-home-assistant-add-it), or
[your own images and other options](athena-details.md#what-the-installer-does).

## Step 5: Add it to Home Assistant

Go to Settings → Devices & services. The Show should be under Discovered as an ESPHome device. Add it and
paste the key the installer printed. It's also in `backups/<serial>/home-assistant.key`.

If it doesn't appear, add the ESPHome integration by hand with the unit's address and port 6053. Then do
the rest of [After installing](getting-started.md#after-installing-every-device).

The USB cable is a root shell: the serial console has no password, in normal running and in rescue. Anyone
who can plug into the unit can get root on it.

## Updates

Updates come through Home Assistant's update card. A new release goes into the slot that isn't running and
is on trial for three boots. If it never settles, the unit goes back to the other one.

An update with a new kernel may restart twice. [Updates](athena-details.md#updates) covers SSH updates and
rolling back.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The installer says the screen isn't tested | See [Which screen](#which-screen). |
| The speaker tuning isn't known | See [A Fire OS version the installer doesn't know](#a-fire-os-version-the-installer-doesnt-know). |
| `boot` is TECHO5's, so there is no tuning to read | Pass Fire OS's boot with `--stock-boot <file>`: the `p20-boot.img` from your first backup. |
| It can't mount userdata | Mount Data in TWRP (Mount menu) and run it again. |
| A partition "did not read back as written, twice" | **Don't restart the unit.** Run the installer again from TWRP, or go [back to Fire OS](#the-way-back-to-fire-os). |
| `lk` did not read back right | **Don't restart the unit.** Run the commands the installer prints. |
| The Wi-Fi passphrase can't be asked for (Git Bash) | Use PowerShell or Command Prompt, or `winpty`, or `--wifi-passphrase-file`. |
| The console didn't show slot `a` | Read the Show's screen. Your computer may just not see the console. On RESCUE, the boot logs are in `/data/techo5-linux/`. |
| Updates fail with "bytes free on /data/techo5-linux" | [Userdata is full](#userdata-is-full). |
| "the store has no room for the new slot" | [The store did not grow](#the-store-did-not-grow). |

### Userdata is full

TECHO5's `/data` is a folder on Fire OS's userdata partition, and an update downloads there first (about
85 MB). If Fire OS left userdata nearly full, TECHO5 installs fine and then every update fails with "bytes
free on /data/techo5-linux".

The usual cause is an update Fire OS downloaded and never installed, often over 1 GB. The update card
names it and its size, and the installer warns when userdata has under 300 MB free. It's safe to delete,
since Fire OS downloads it again if it's ever needed. Over SSH or the USB console:

```
rm -rf /store/userdata/ota_package/*
sync
```

Then press Install again.

If that folder is empty, or you want more room for add-ons, you can also delete Fire OS's app cache, about
100 MB. TECHO5 doesn't use it, and Android normally builds it again if you go back to Fire OS:

```
rm -rf /store/userdata/dalvik-cache/*
sync
```

Leave the other folders alone. `techo5` is TECHO5's own, with your settings and add-ons, and the rest
belongs to Fire OS. The installer's backup doesn't include userdata, so it can't bring back anything you
delete there. Don't do a factory reset either: it erases `techo5` too.

Still not enough room? Remove an add-on you don't use, or open an issue.

## Which screen

Tested: ILI9881C with BOE glass, JD9365 with KD/HSD glass, and JD9365 with BOE glass (new). TECHO5's
kernel has settings for the others, but nobody has tried them on a unit. The installer goes on by itself
only on a tested one. Otherwise it stops and names the screen.
[All the screens](athena-details.md#screens).

To try an untested one, add `--force-panel`, with `--wifi` and `--ssh-key` so you can still reach the unit
if the screen stays dark. TECHO5 should still start and show up in Home Assistant. Please tell us on GitHub
which screen it was.

To go back to Amazon's kernel, which drives every screen: start TWRP (it shows on the screen with its own
kernel), write your backup's `boot`, then install with `--kernel amazon`.

```
adb exec-in "dd of=/dev/block/mmcblk1p20 bs=1048576" < backups/<serial>/partitions/p20-boot.img
python3 tools/install-athena.py --kernel amazon --name Kitchen
```

PowerShell has no `<`, so run the first line through `cmd /c "..."`.

## The microphone mute

The mute button sets a hardware latch, and only the button lets it go. Home Assistant and the screen have
their own software mute, which they can lift again. The button always wins. The details and pictures are in
[The microphone mute](athena-details.md#the-microphone-mute).

## Stereo speakers

The two speakers play in mono by default. Turn on **Stereo speakers** in Home Assistant or on the setup
page. Stereo can make the wake word harder to catch while music plays.
[More](athena-details.md#stereo-speakers).

## A Fire OS version the installer doesn't know

The installer knows the speaker tunings of Fire OS 7080; 7082's are the same. If it says yours isn't
known, nothing was written. You can use `--kernel amazon`, or print what your backup holds and open an
issue with the Fire OS version and the hashes:

```
python3 tools/install-athena.py --show-amp-tables backups/<serial>/partitions/p20-boot.img
```

[Adding a tuning yourself](athena-details.md#adding-a-speaker-tuning).

## The store did not grow

This is for an update that fails with "the store has no room for the new slot". It happens on units
installed before v1.2.24 on Amazon's kernel ([why](athena-details.md#the-store)). Grow the store once from
TWRP, with nothing mounted:

```
adb shell e2fsck -fy /dev/block/mmcblk1p21
adb shell resize2fs /dev/block/mmcblk1p21
adb shell e2fsck -fn /dev/block/mmcblk1p21
adb reboot
```

The last `e2fsck` should report the filesystem clean. The store is then about 3 GB and updates install
again. Thanks to the reporter of [#192](https://github.com/HuskerMinion/techo5/issues/192) for working this
out.

## The boot layer (opt-in)

The boot layer is a small boot menu that runs before TECHO5. With it, a release whose kernel doesn't boot
gets three tries, then the unit goes back to the other slot by itself. Without it, a kernel that doesn't
boot needs mtkclient to fix. It is new, so try it on a unit you can open up or reflash.

The unit must already run TECHO5's own kernel, with its current slot committed. Start TWRP, then:

```
python3 tools/install-athena.py --boot-layer
```

It changes nothing until you confirm. [What it changes](athena-details.md#the-boot-layer).

To go back, from TWRP:

```
python3 tools/install-athena.py --boot-layer-off
```

By hand, from TWRP:

```
adb exec-in "dd of=/dev/block/mmcblk1p20 bs=1048576" < backups/<serial>/boot-layer/p20-boot.img
adb shell "dd if=/dev/zero of=/dev/block/mmcblk1p6 bs=32 seek=64 count=1; sync"
```

If TWRP doesn't start, hold Volume Down while it powers on for fastboot, then
`fastboot flash boot backups/<serial>/boot-layer/p20-boot.img`. The boot layer's record stays behind. It
does no harm, and you can clear it from TWRP later with the second line above.

## The way back to Fire OS

TECHO5 changed `boot` and `system` (and maybe the logo). Stream your backup of both back from TWRP, from a
Git Bash, Linux or macOS shell. In PowerShell, run each line through `cmd /c "..."`.

```
adb exec-in "dd of=/dev/block/mmcblk1p20 bs=1048576" < backups/<serial>/partitions/p20-boot.img
adb exec-in "dd of=/dev/block/mmcblk1p21 bs=1048576" < backups/<serial>/partitions/p21-system.img
```

Restore both, because Fire OS's `system` doesn't start on TECHO5's kernel. If you installed with
`--kernel amazon`, restore `p21-system.img` only. The TECHO5 logo can stay.

**Never write `tee1`, `lk` or the preloader**, even from a full backup.

If the installer says your backup is not a Fire OS backup, it was made with TECHO5 already on the unit. Use
the one made before the first install.

Fire OS replaces TWRP with Amazon's recovery the first time it starts. To get TWRP back, write
`p7-recovery.img` from the same backup with mtkclient, with the unit in download mode:
`mtk w recovery p7-recovery.img`.

If you want to come back to TECHO5 later, keep the unit off the network. An update might remove the unlock
or TWRP. That's a guess, not tested.

Everything else is in [Show 8 2nd gen details](athena-details.md). The Linux port is by HuskerMinion.
