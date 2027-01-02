# Building TECHO5 yourself

You don't need any of this to install or update a Show 5. `tools/install-show.py` and Home
Assistant's update card use the signed releases. This page is for changing the daemon or the images.

The Echo Dot and Echo Spot have their own pages:
[techo5-dot docs/building.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/building.md) and
[techo5-spot docs/building.md](https://github.com/HuskerMinion/techo5-spot/blob/main/docs/building.md).

## 1. Set up your computer

Everything is Go, Python 3 and bash. Two builds need Linux: the root filesystem (it runs Alpine's
package manager under QEMU) and the kernel.

**Linux** (Ubuntu or Debian; other distributions have the same packages under similar names):

```
sudo apt install git python3 qemu-user-static binfmt-support uidmap \
    build-essential bc bison flex libssl-dev curl xz-utils bzip2
```

and Go 1.27 or later from [go.dev/dl](https://go.dev/dl/) (distribution packages are often older).

**Windows:** install [Git for Windows](https://git-scm.com/download/win) (its Git Bash runs the
`.sh` scripts), [Go](https://go.dev/dl/) and [Python 3](https://www.python.org/downloads/). Then
install WSL with Ubuntu (`wsl --install -d Ubuntu`) and, inside Ubuntu, the Linux packages above. The
root filesystem build runs in WSL on its own when you start it from Git Bash; the kernel build is run
inside Ubuntu. On Windows, type `python` where this page says `python3`.

**macOS:** `xcode-select --install` (git, Python 3), then `brew install go bash`: the scripts need a newer
bash than the 3.2 that comes with macOS. The daemon and the
boot image build on macOS. The root filesystem is built on a running Show instead (step 4 does that
over SSH), but the helpers it carries (AirPlay 2, the video decoder and Tailscale, in `bin/`)
and the kernel need a Linux machine or virtual machine.

Get the code (the three repositories side by side, if you build for more than one device):

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
```

## 2. Fetch the inputs

```
python3 tools/fetch-inputs.py --device show
```

That fills `inputs/` (git-ignored) with Alpine's base image, `busybox.static`, `apk.static`, the rescue
environment's packages and the wake word models, each from its public source. The root filesystem
build looks for `apk.static` in your home directory, so on Linux (or inside WSL's Ubuntu) also run:

```
mkdir -p ~/apk && cp inputs/apk.static ~/apk/apk.static
```

(From WSL the repository is under `/mnt/c/...` or wherever you cloned it.)

**From your own Show, for a boot image only:** its LineageOS boot image, as
`inputs/boot-lineage-18.1-20260904-cronos.img`. The installer keeps one in `backups/<serial>/`, or with
LineageOS running and Rooted debugging on: `adb pull /dev/block/mmcblk0p9 inputs/boot-lineage-18.1-20260904-cronos.img`.

This one file is yours and stays yours. Every board needs its own — the header, the load addresses and
the kernel command line in a boot image come from the one it was built against, so a Show 8's image has
to start from a Show 8's. It is Amazon's, it is specific to your unit, and this project neither fetches
it nor publishes it. `fetch-inputs.py` takes only what is public; the donor image is the one input you
supply yourself, on every board.

No vendor tree (LineageOS's Wi-Fi and Bluetooth drivers and firmware) is needed or published: each
Show keeps its own in the slot store.

## 3. The daemon

```
cd echod
go test ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -o ../bin/echod-arm ./cmd/echod
cd ..
```

(Run `go test` on Linux, or in WSL on Windows: the daemon is Linux-only, and a few hardware packages only build there. The Dots, the Spot and the TECHO5 Panel have their own builds, so also run it with `-tags dot`, `-tags dot,donut`, `-tags spot` and `-tags panel`, as CI does; the Dot 5th and 4th gen's tags are below.) To try a daemon on a Show
already running TECHO5: turn on its SSH switch in Home Assistant with a key sent through the
`ssh_keys` action, copy the binary over, and bind it in place until the next reboot. The devices
have no SFTP server, which `scp` uses by default since OpenSSH 9, so `-O` asks for the old way:

```
DEVICE=192.168.x.y   # the device's IP address
scp -O bin/echod-arm root@$DEVICE:/run/echod-test
ssh root@$DEVICE 'mount --bind /run/echod-test /usr/local/bin/techo5 && killall techo5'
```

It goes in `/run`, which is memory, root's alone and not capped, rather than `/tmp`: `/tmp` is bounded
at 32 MB, which is less than a daemon, and anyone on the device can write to it.

The Echo Dot 5th gen (2022, `cannoli`) has a build of its own, `-tags dot,cannoli` (the MT8519's capture
off UL9 on card 0, the TLV320ADC5140 or AK5704 microphone converter with playback looped back beside it,
the MAX98396 or TAS2764 speaker amplifier, and the IS31FL3246 or LP5036 ring; the buttons and the mute
latch are the Dot 3's), published alongside the Dot 2 and Dot 3 on `techo5-dot`:

```
cd echod
go test -tags dot,cannoli ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags dot,cannoli -o ../bin/echod-cannoli ./cmd/echod
```

The Echo Dot 4th gen (2020, `brownie`) is the Dot 5th gen's build with its own board files,
`-tags dot,cannoli,brownie` (the MT8512's four microphones behind the HiFi DSP, the TAS5805M
amplifier and the LP5036 ring), published alongside the other Dots on `techo5-dot` (`echod-arm-brownie`):

```
cd echod
go test -tags dot,cannoli,brownie ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags dot,cannoli,brownie -o ../bin/echod-arm-brownie ./cmd/echod
```

The Echo 4th gen (2020, `laser`) is the Dot 4th gen's build with its own board files,
`-tags dot,cannoli,brownie,laser` (the same MT8512 platform, with six microphones on two TLV320ADC5140s,
two TAS5805M amplifiers and twenty-four LEDs on two LP5036s), published alongside the other Dots on
`techo5-dot` (`echod-arm-laser`, root filesystem `techo5-laser-rootfs`; installer `install-laser.py`):

```
cd echod
go test -tags dot,cannoli,brownie,laser ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags dot,cannoli,brownie,laser -o ../bin/echod-arm-laser ./cmd/echod
```

The release builds the Dot 5th, 4th (32-bit) and 3rd gen for size, about 2 MB smaller, so an update fits beside
Fire OS, or on the 2019 Dot 3. The flags are in `tools/echod-size-flags.txt`. A new package that handles sound goes on its list. The
commands above leave the flags out, and that build works the same.

The Echo Pop 1st gen (`churro`, MT8519, arm64, Linux 6.18) is `-tags dot,cannoli,churro`, the Dot 5th gen's
build with its own board files on a 64-bit userspace, published alongside the other Dots on `techo5-dot`
(`echod-arm64-churro`; its kernel is built from `tools/linux/mt8519/kernel`):

```
cd echod
go test -tags dot,cannoli,churro ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags dot,cannoli,churro -o ../bin/echod-arm64-churro ./cmd/echod
```

The Echo Plus 2nd gen (`lidar`, MT8516, arm64, Linux 7.3) is `-tags dot,lidar`, the Dot 2nd gen's build with
its own board files on a 64-bit userspace (`echod-arm64-lidar`):

```
cd echod
go test -tags dot,lidar ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags dot,lidar -o ../bin/echod-arm64-lidar ./cmd/echod
```

The Lenovo Smart Clock Essential with Alexa (`iris`, Amlogic A113X) is `-tags dot,iris`, the Dot 2nd gen's
build with its own board files. It is experimental, and no release carries it:

```
cd echod
go test -tags dot,iris ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -tags dot,iris -o ../bin/echod-arm-iris ./cmd/echod
```

What is read off the hardware and what is still open (which of the converter's channels is which
microphone on the top, which of eTDM2's two slots the mono amplifier plays) is said at the top of
`internal/hardware/mic/device_cannoli.go`, `internal/hardware/speaker/paths_cannoli.go` and
`internal/hardware/led/led.go` (`ClassRingDir`). `echod tools led walk` lights the ring one channel at a
time, which is how its order is mapped.

## 4. The root filesystem

[tools/linux/deploy-rootfs.sh](../tools/linux/deploy-rootfs.sh) builds the daemon and tools and then the
root filesystem ([mkrootfs.sh](../tools/linux/mkrootfs.sh), with the packages in
[packages-rootfs.txt](../tools/linux/packages-rootfs.txt)). It stops unless `bin/` already holds the
helpers every image carries, so build those first: [AirPlay 2](#airplay-2),
[The video decoder](#the-video-decoder) and [Tailscale](#tailscale), below. Then:

```
bash tools/linux/deploy-rootfs.sh --out build/rootfs.tar.gz --version v0.0.0-test                  # Linux, or Git Bash on Windows
HOST=<address> bash tools/linux/deploy-rootfs.sh --version v0.0.0-test --install                      # build and install on a running Show
```

The first keeps the tarball. The second sends it to a Show (SSH on, as above) and installs it into the
spare slot, where it boots on trial at the next restart (add `--reboot` to restart at once) and falls back if it doesn't settle. On macOS only the second
works: the build then runs on the Show itself, which takes a few minutes longer.

## 5. The kernel (Bluetooth)

LineageOS's kernel has no Bluetooth stack. [tools/linux/build-kernel.sh](../tools/linux/build-kernel.sh)
rebuilds it at the exact commit the LineageOS image came from, so the vendor modules still load, with
Bluetooth added. On Linux, or inside WSL's Ubuntu:

```
bash tools/linux/build-kernel.sh -o inputs/Image.gz-dtb-bt
```

Its header lists the source checkout and the toolchain (Arm's GCC 8.3, downloaded without root).
On a Show 5, releases also take `amzn,mic-downmix` out of the kernel's device trees, so the daemon gets
both microphones instead of their average: run `patch-dtb.py` on the kernel as
[tools/linux/README.md](../tools/linux/README.md) shows (it needs `python3 -m pip install fdt`) and give
its output to step 6 as `KERNEL`.

**Which configuration.** All three Shows build from the same kernel commit and differ in
`DEFCONFIG` (and, on the two 1st gen boards, `PATCHES`), and each wants a `KOUT` of its own so one board's objects are not read as another's:

| Board | `DEFCONFIG` | |
|---|---|---|
| Echo Show 5 2nd gen | `cronos_defconfig` | the default |
| Echo Show 5 1st gen | `checkers_defconfig` | plus `PATCHES=tools/linux/patches` |
| Echo Show 8 1st gen | `crown_defconfig` | plus `PATCHES=tools/linux/patches` |

Every board also gets [tools/linux/patches/mt8163](../tools/linux/patches/mt8163) without asking
(`BASE_PATCHES`; set it empty only to build the tree as it is), two fixes for the SPI bus the
microphone FPGA is read over (#917):

- `mt8163-0001-spi-late-interrupt-after-timeout.patch`: an SPI interrupt that arrives after its
  transfer timed out panicked the kernel (a NULL `cur_msg` in `mtk_spi_interrupt`), every hour or two
  on some 1st gen Show 5s. It backports upstream Linux f83a96e5f033 and makes the driver forget a
  transfer once it ends or times out, so a late interrupt finds nothing to work on.
- `mt8163-0002-mic-capture-survives-a-failed-transfer.patch`: the microphone driver tries a failed
  transfer again instead of stopping the microphones until the stream is reopened, and gives up
  after 25 failures in a row.

Both are the same fixes the LineageOS Echo Kiosk Satellite project shipped (jxlarrea, issue #78),
apart from what TECHO5 added to the first: clearing a pending interrupt (a read of `SPI_STATUS0`)
after the controller is reset, and `READ_ONCE()`/`WRITE_ONCE()` on the transfer the handler works on.

Both 1st gen boards have a mute latch that the 2nd gen doesn't, and `tools/linux/patches` holds three
fixes for it:

- `checkers-0001-mic-enable-on-capture.patch` puts the microphone pin back when a capture stream opens
  and the latch reads ungated.
- `checkers-0002-camera-follows-the-latch.patch` lets the camera follow the latch itself, so a quick
  tap to unmute no longer leaves the camera blocked until a reboot, and starts the driver from the
  latch's real state after a boot with it engaged. A mute that is still being turned on counts as on,
  and a state pin that can't be read counts as muted.
- `checkers-0003-mute-button-follows-a-short-press.patch` keeps the driver's idea of the latch right
  after a quick tap to unmute, so the next long press mutes instead of doing nothing.

A fourth isn't about the latch:

- `checkers-0004-jack-plugged-in-at-boot.patch` lets a unit start with a plug in the headphone jack.
  The jack driver asked for its interrupt before it was ready to handle it, and a plug already in at
  power-on fired that interrupt over and over, so the boot hung at the logo. The 2nd gen Show 5 has
  the driver too, but its device tree turns the jack off, so it never starts there.

Despite the names they are not only for the 1st gen Show 5: they touch `drivers/misc/gating.c`,
`include/misc/gating.h`, `mt_soc_machine.c`, the checkers and crown camera drivers and the jack
driver (`accdet_amzn.c`), and the Show 8 has the same latch and the same jack setup.
`crown_defconfig` is in the Amazon kernel tree already, beside the others, at the same commit — it was diffed against a Show 8's
own `/proc/config.gz`, 1341 options each side and no differences either way.

## 6. The boot image

```
KERNEL=inputs/Image.gz-dtb-bt bash tools/linux/build-image.sh -o build/techo5-boot.img --no-key
```

`--no-key` is how releases are built: the rescue environment then accepts only SSH keys already on the
unit. Put your public key at `inputs/techo5_ed25519.pub` and leave `--no-key` out to have it built in.

`KERNEL_IMAGE` is the donor: your own unit's LineageOS boot image, which the new image takes its
header, load addresses and command line from (step 2). It defaults to the 2nd gen Show 5's, so on a
1st gen or a Show 8 point it at that unit's own:

```
KERNEL_IMAGE=inputs/boot-lineage-crown.img KERNEL=inputs/Image.gz-dtb-crown-bt \
  bash tools/linux/build-image.sh -o build/techo5-boot-crown.img --no-key
```

**Build the image you are going to publish, and boot that one.** An image built with a key in it and
the same image built `--no-key` are different files, and only the one you booted is known to work —
`release.ps1` refuses an image carrying `root/.ssh/authorized_keys`, so the keyed one is not the one
that ships.

## 7. Install your build

On a Show still running LineageOS, the installer takes your files in place of the release's:

```
python3 tools/install-show.py --serial <serial> --name Kitchen --boot build/techo5-boot.img --rootfs build/rootfs.tar.gz
```

On a Show already running TECHO5, step 4's `--install` puts a root filesystem in the spare slot. A boot
image goes on with `fastboot flash boot` (with the Show in fastboot, docs/install.md step 3).

## Optional: the echo canceller

[tools/linux/build-aec.sh](../tools/linux/build-aec.sh) compiles the WebRTC echo canceller helper for
armv7 (Linux or WSL). `deploy-rootfs.sh` includes `bin/techo5-aec-arm` when it exists. A release needs it: `release.ps1` refuses
a Show, athena, Skylight or ThinkSmart View rootfs without it.

The `techo5-aec` WebRTC echo canceller is separate from the optional
[External microphone ASP interface](external-asp.md). Building or installing one does not install or
enable the other.

## The GPU helper (every screen model but the ThinkSmart View)

[tools/gpu/build.sh](../tools/gpu/build.sh) builds `bin/techo5-gpu-arm`, the helper that draws the
screen on the GPU, and [tools/linux/build-mesa.sh](../tools/linux/build-mesa.sh) the cut-down Mesa it
loads (panfrost, EGL, GLES and GBM, no LLVM). Both run in an armv7 Alpine container with Docker (QEMU
on an x86_64 host: the helper takes a minute, Mesa about an hour), or with `--cross` in an x86_64
container with clang and no emulation (Mesa in about ten minutes). A release needs them:
`release.ps1` refuses a Show, Spot, athena or Skylight rootfs without the helper, its board's Mesa
and Mesa's licenses (the ThinkSmart View's carries neither). A unit still draws on the cores where
the GPU cannot be used.

| Model | GPU | Kernel driver | Mesa |
|---|---|---|---|
| Show 8 2nd gen (athena) | Mali-G72 MP3 | panfrost (mainline) | `build-mesa.sh` → `bin/techo5-mesa-arm.tar.gz` |
| Skylight Calendar 15 | Mali-G52 2EE | panfrost (mainline) | the same |
| Show 5 1st and 2nd gen, Show 8 1st gen, Echo Spot (MT8163) | Mali-T720 MP2 | Arm's kbase (`/dev/mali0`, the vendor 4.9 kernel) | `build-mesa.sh --kbase` → `bin/techo5-mesa-arm-kbase.tar.gz` (run on a 1st gen Show 5 and a Spot; every MT8163 unit's kernel reports the same T720 r1p0) |
| ThinkSmart View, Lenovo Smart Display 8 (APQ8053) | Adreno 506 | msm (msm8953-mainline) | `build-mesa.sh --freedreno` → `bin/techo5-mesa-arm-freedreno.tar.gz` (run on a Smart Display 8; no image carries it yet) |

athena's and the Skylight's images (`DEVICE_OVERLAY`) carry the helper with the first Mesa; the Show
and Spot images (no overlay) with the kbase one. With `--kbase`, `build-mesa.sh` applies
[tools/linux/patches/mesa](../tools/linux/patches/mesa): a backend for Mesa's `pan_kmod` that talks to
kbase, so panfrost runs on the vendor kernel's own Mali driver with nothing of Arm's or Amazon's in user
space, and the helper draws on `/dev/fb0` through EGL surfaceless. Those three patches, the helper's
framebuffer path, the kbase check tools and the `--kbase` and `--cross` builds are bjakra's, from the
[sauerkraut5](https://github.com/bjakra/sauerkraut5) fork (MIT), first run on a 1st gen Show 5 there;
a fourth patch ends the helper when kbase ends its context, so the daemon falls back to the cores, and a
fifth makes a wait whose time is up read the finished jobs first, so a job that is done is not reported
as timed out.
[tools/gpu/kbase](../tools/gpu/kbase) has the tools that check the path on a unit (a kbase probe, a GL
smoke test, a job the GPU cannot finish).

## Optional: the JPEG decoder (Show 8 2nd gen)

[tools/jpeg/build.sh](../tools/jpeg/build.sh) builds `bin/techo5-jpeg-arm`, a small static helper that
decodes photos and camera pictures with libjpeg-turbo's NEON code, at a half, a quarter or an eighth of
their size where that still covers the screen. It builds libjpeg-turbo itself from the release it names,
in an armv7 Alpine container with Docker (a few minutes under QEMU); `arm64` as an argument builds it for
a 64-bit root filesystem. An athena image carries it when it is there, and the daemon decodes in Go
without it. A release needs it: `release.ps1` refuses an athena rootfs without it and without
libjpeg-turbo's licenses.

## Spotify Connect

[tools/linux/build-librespot.sh](../tools/linux/build-librespot.sh) builds `bin/techo5-librespot-arm`,
librespot for Spotify Connect (Linux or WSL, with Rust's armv7 musl target and cargo-zigbuild; its header
has the setup). `deploy-rootfs.sh` includes it when it exists, and `release.ps1` refuses a rootfs without
it.

## AirPlay 2

[tools/linux/build-shairport-sync.sh](../tools/linux/build-shairport-sync.sh) builds
`bin/techo5-shairport-sync-arm`, shairport-sync with AirPlay 2, and `bin/techo5-nqptp-arm`, the clock it
needs (Linux or WSL, with zig and, from apt,
`autoconf automake libtool pkg-config xxd libplist-utils`). Every image `deploy-rootfs.sh` builds carries both, and it stops when they
are missing; a release built from a worktree needs them copied into its `bin/`. On the device they let an
iPhone group it with other AirPlay 2 speakers; where they can't run, the daemon keeps the classic receiver
from Alpine. Its sources are checked against the SHA-256s in the script, and it prints the binaries' own.

The Echo Dot 4th gen and the Echo Pop on Linux 6.18 have a 64-bit userland, so theirs are built with
`-a arm64`, as `bin/techo5-shairport-sync-arm64` and `bin/techo5-nqptp-arm64`, against the aarch64 Alpine
minirootfs in `inputs-churro/`. techo5-dot's `build-dot-rootfs.py` takes them by those names.

## The video decoder

Every image carries a small ffmpeg for the video player and live cameras. It is not optional:
`deploy-rootfs.sh` stops when it is missing.

- [tools/linux/build-ffmpeg.sh](../tools/linux/build-ffmpeg.sh) builds `bin/techo5-ffmpeg-arm`, the
  32-bit one every image carries (Linux or WSL).
- [tools/linux/build-ffmpeg-arm64.sh](../tools/linux/build-ffmpeg-arm64.sh) builds
  `bin/techo5-ffmpeg-arm64`: the same ffmpeg for aarch64, fully static, with H.265, VP8 and VP9 added. It
  is a cross build in WSL or on x86_64 Linux (under a minute once its build root is made). Only the
  Show 8 2nd gen (athena), Skylight and ThinkSmart View images carry it, beside the 32-bit one, and the daemon runs it
  on their 64-bit kernels. `deploy-rootfs.sh` stops when it is missing from any of them.
  OpenSSL is linked into it, so an OpenSSL fix needs a rebuild: `ROOTS=fresh` makes the build root again
  with Alpine's current packages.

Both go in `bin/`, which git ignores. A release built from a worktree needs both copied into its `bin/`.

## Tailscale

Every image `deploy-rootfs.sh` builds carries Tailscale's daemon ([docs/tailscale.md](tailscale.md)), and
it stops when it is missing.
[tools/linux/build-tailscaled.sh](../tools/linux/build-tailscaled.sh) builds `bin/tailscaled-arm64` and
its license from Tailscale's own release source, pinned and checked by SHA-256, with Go (Linux or WSL,
under a minute). One static arm64 build serves every image, on the devices' 64-bit kernels; on a 32-bit
one (an athena on Amazon's kernel) the daemon doesn't offer Tailscale. The build is
reproducible: the same script gives the same bytes on any machine. A release built from a worktree needs
it copied into its `bin/` as well, with `tailscaled-arm64.LICENSE`.

A device gets a newer Tailscale only with a release, so `release.ps1` checks the pin before it
publishes a root filesystem ([tools/check-tailscale-pin.py](../tools/check-tailscale-pin.py)): it goes
on with a warning when the pinned version is one stable series behind Tailscale's latest release, and
stops when it is two or more behind, when a
[Tailscale security bulletin](https://tailscale.com/security-bulletins) is newer than the pinned
release and a newer release is out, when GitHub or tailscale.com can't be asked, or when an image's
`tailscaled` isn't a build of the pinned version. A bulletin newer than a pin that is already
Tailscale's latest release is only a warning that names it, to be read: Tailscale usually publishes
a bulletin some days after the release with the fix. If GitHub refuses for asking too often, set
`GH_TOKEN`. `-AllowStaleTailscale` ships anyway and prints what it overrode. The Spot's release
(techo5-spot's `tools/release-spot.ps1`) runs the same check, with the same switch. To move the pin,
set `TS_VERSION` and `TS_SHA256` (the SHA-256 of the release's source archive from GitHub) in the
script, check its `ts_omit` tags against the new source's `feature/featuretags/featuretags.go` as the
script's header says, build, and test a join on a device.

## The Japanese font

No image carries a Japanese font: a Show or a Spot whose screen language is Japanese downloads
one into its fonts folder (`echod/internal/feature/cjkfont`), from the release that first published it,
checked against the size and SHA-256 pinned there. [tools/fonts/make_cjk_font.py](../tools/fonts/make_cjk_font.py)
builds `bin/techo5-noto-sans-jp.tar.gz`, Noto Sans JP (SIL Open Font License) cut down to kana and the
everyday kanji, with its license, from google/fonts at a pinned commit, with a pinned fontTools
(`pip install fonttools==4.65.0`). The same script gives the same bytes; release.ps1 checks them against
the pin.

The emoji font comes the same way: a Show or a Spot downloads it the first time its screen has an emoji
to draw, pinned in `echod/internal/feature/cjkfont/emoji.go`.
[tools/fonts/make_emoji_font.py](../tools/fonts/make_emoji_font.py) builds `bin/techo5-noto-emoji.tar.gz`,
Noto Emoji (the black-and-white one, SIL Open Font License) at one weight with its license, from
google/fonts at a pinned commit, with the same pinned fontTools.

The color emoji come with it, pinned in `echod/internal/feature/cjkfont/coloremoji.go`.
[tools/fonts/make_color_emoji_font.py](../tools/fonts/make_color_emoji_font.py) builds
`bin/techo5-fluent-emoji.tar.gz`, Microsoft's Fluent Emoji Flat art (MIT License) as a COLR version 0
font, with its license, from microsoft/fluentui-emoji at a pinned commit, checked by one SHA-256 over
the files it uses (`pip install fonttools==4.65.0 picosvg==0.23.0 skia-pathops==0.9.2 lxml==6.1.3`;
`--cache DIR` keeps the 3,200 small files it fetches). It takes about a minute. Noto Emoji still draws
what Fluent has no emoji for.

## The person detection model

The daemon doesn't carry the person detection model either: a Show or a Spot downloads it (about 300 KB)
the first time person detection is turned on, into `/data/misc/techo5/person`, from the release that
first published it, checked against the size and SHA-256 in
`echod/internal/feature/person/pinned.go`. It is TensorFlow's `person_detect.tflite`, unchanged; the
source keeps it as `echod/internal/feature/person/testdata/person_detect.tflite`, which the tests run
and check against the pin, and the release publishes that file as `techo5-person-detect.tflite`.
release.ps1 checks the pinned release still has it.

The wake word models are the exception, on purpose: openWakeWord's front end (`lib/oww/assets`) and
the stop word (`feature/detect/assets`) stay in the daemon, since hearing the wake word is the
device's core job and has to work before, or without, any download.

## Optional: a CPU profile from a device

To see where the daemon spends its time on a unit, turn SSH on and write the number of seconds to a
file the daemon watches:

```
echo 60 > /run/techo5/profile
```

A few seconds later the profile starts, and when it ends it is written to
`/data/techo5-linux/cpu-<time>.pprof` (the daemon's log says so). Copy it off and read it with
`go tool pprof -top cpu-<time>.pprof`. Nothing listens on the network for this; it only answers that
file, which only root on the device can create.

## Package versions

`tools/linux/packages.txt` names exact Alpine package versions; `packages-rootfs.txt` names packages only. Alpine keeps
only the newest build of each package, so an old version eventually disappears from its mirror:
`fetch-inputs.py` then takes the newest and says so, and a root filesystem build installs whatever
Alpine 3.24 serves that day. Releases don't depend on this: everything a unit or the installer needs
is published with the release, and the lists are brought up to date (and tested) before a release.

What version arrives floats; what arrives unchecked does not. Every package `fetch-inputs.py` keeps has
to match the checksum Alpine's index gives for it and the datahash inside the package itself, and the
wake word models come from two commits pinned in the script, each file pinned to a sha256. Moving a model
pin is an edit at the top of `tools/fetch-inputs.py`, the commit and the sum of each file that changed; the script prints what a file now hashes
to when it does not match, and techo5-dot's `tools/install-dot.py` carries the same pins for the models
it puts on a Dot.

## Custom screens (other boards)

A board of your own can add full-screen pages of its own. Each one registers itself from its own file
in `echod/internal/feature/display` with `registerScreen`: whether the device offers it, what a frame
shows, how it is drawn, what a finger does and how often it moves. `custom_screens.go` and
`render_custom.go` keep what the screens share: their tabs and the ×, the edge swipes, "go home" and
the voice assistant's pages. A screen may keep its page between frames and has a cache of its own.

Once a build has a custom screen, Home Assistant gets an **Idle screen** select: the clock, or one of
the screens shown in its place whenever the clock would be. Music, a dashboard and everything else that
takes the screen still come first, and the × or a swipe from the left edge puts the screen away for two
minutes. With no screen registered, as in TECHO5's own builds, nothing changes and there is no Idle
screen select.

## Releases (maintainer)

`tools/release.ps1` (Show 5), techo5-dot's `tools/release-dot.ps1` and techo5-spot's
`tools/release-spot.ps1` sign a manifest with the key in `TECHO5_SIGN_KEY` and publish with `gh`. They
are PowerShell scripts for the maintainer's Windows machine. Devices only take a manifest signed by the
project's key, and the installers check the same signature before they believe a manifest, so a fork
publishing its own releases needs its own key, a daemon built with its public key
(`echod/internal/update/trust.go`) and the same key in `tools/techo5lib.py` (`RELEASE_KEY`).

`TECHO5_SIGN_KEY` never leaves the maintainer's machine — it is not a GitHub Actions secret, and the
build itself does not need to happen locally to keep that true. Pushing a release tag runs
[.github/workflows/build.yml](../.github/workflows/build.yml), which tests every device's build and
builds `echod-arm`, `echod-arm-dot`, `echod-arm-donut`, `echod-arm-cannoli`, `echod-arm-brownie`, `echod-arm-laser`, `echod-arm64-brownie`, `echod-arm64-churro`, `echod-arm64-lidar` and `echod-arm-spot`, the TECHO5 Deck agents and, on a Show tag, the Show 8 2nd gen's U-Boot (the boot
layer), on GitHub's own runners, attesting (via
Sigstore, keyless) that they came from that exact commit and tag — so anyone, not just the maintainer,
can check a release actually matches this repo's source instead of trusting that it does.

Each device keeps its own version numbers, and Home Assistant compares the version a device's daemon
reports with its release's, so the tag names the device: `vX.Y.Z` for the Show, `dot-vX.Y.Z`,
`spot-vX.Y.Z`. The binaries are stamped `vX.Y.Z`. All tags go on this repository, since the daemon
for all three is built here:

```
git tag v0.6.0 && git push origin v0.6.0                       # the Show; triggers the workflow
gh run download -n techo5-v0.6.0 -D bin                        # once it finishes
bash tools/linux/third-party-sources.sh v0.6.0                 # build/techo5-third-party-sources-v0.6.0.tar.gz
.\tools\release.ps1 -Version v0.6.0 -Notes "..." -PrebuiltArm bin\echod-arm -PrebuiltArmDot bin\echod-arm-dot -Agents bin -ThirdPartySources build\techo5-third-party-sources-v0.6.0.tar.gz
```

The images carry programs built from others' sources (FFmpeg, Shairport Sync, nqptp, librespot, Mesa, libjpeg-turbo; see
NOTICE), with their licenses in `/usr/share/licenses`. Their licenses want the source beside the
binaries, so every release attaches it: `third-party-sources.sh` downloads each source the build scripts
name, checks its SHA-256 (SHA-512 for Mesa's and libjpeg-turbo's), and packs it with the patches, licenses and build scripts. The three release
scripts refuse to publish without `-ThirdPartySources`; the Dot and the Spot take the same archive.

The Show release also carries the Show 8 2nd gen (athena) and Skylight files: `-AthenaRootfs`,
`-AthenaImage`, `-AthenaBoot` and `-AthenaKernelSource` for the first, `-SkylightRootfs`,
`-SkylightStore`, `-SkylightBoot`, `-SkylightInstaller` and `-SkylightKernelSource` for the second
(`-NoSkylight` to leave them out). The ThinkSmart View's six files go in the same way (`-ThinkSmartRootfs` and the five
`tools/linux/thinksmart/release-images.sh` prints with it). Once
[techo5-lenovo](https://github.com/HuskerMinion/techo5-lenovo) has published the same version, `-Lenovo` names the
files of that release instead. athena's U-Boot goes in from CI as `-AthenaUBoot` and `-AthenaUBootSource`. The param block in `tools/release.ps1` says what each one is.

The Show 5 2nd gen on Linux 6.18 (cronos) goes in the same release as `-Cronos618Rootfs`, `-Cronos618Boot`,
`-Cronos618Source` and `-Cronos618WifiSource` (build.sh's `mt76x8_wlan-cronos-source.tar.xz`, the Wi-Fi module's complete source,
published as `mt76x8-wlan-techo5-cronos618-<version>-source.tar.xz`), all four or none (a release without them leaves the units on 6.18 where they are). Build them from one
kernel build: `BOARD=cronos LLVM=1 tools/linux/mt8163/kernel/build.sh` writes `boot-cronos.img`, `rootfs-modules-cronos.tar.gz`
and `linux-<kver>-techo5-mt8163-source.tar.xz` (its `check-boot.py --system` runs inside), then
`MODULES_TGZ=<out>/rootfs-modules-cronos.tar.gz KERNEL_IMAGE=<out>/boot-cronos.img tools/linux/cronos618/build-rootfs.sh --version vX.Y.Z OUT.tar.gz`
(with `bin/` holding the same daemon, ffmpeg, GPU helper and Mesa as the other Shows' rootfs). `release.ps1` checks the rootfs is
`T5_BOARD=cronos618` with update key `arm-cronos618`, carries exactly that boot image and its modules, has the GPU helper and no JPEG
decoder, and holds no mic FPGA program (that is cut from each unit's own 4.9 kernel and never shipped); it runs `check-boot.py
--board cronos --system` and `check-source.py`, and publishes `techo5-rootfs-cronos618-<version>.tar.gz`,
`techo5-boot-cronos618-<version>.img` and `linux-<kver>-techo5-cronos618-<version>-source.tar.xz`, with the rootfs under
`arm-cronos618` in the signed manifest. `python3 tools/test_cronos618_release.py` covers the script's names.

The Show 5 1st gen on Linux 6.18 (checkers) is built the same way, from one kernel build:
`BOARD=checkers LLVM=1 tools/linux/mt8163/kernel/build.sh` writes `boot-checkers.img` and
`rootfs-modules-checkers.tar.gz`, then
`MODULES_TGZ=<out>/rootfs-modules-checkers.tar.gz KERNEL_IMAGE=<out>/boot-checkers.img tools/linux/checkers618/build-rootfs.sh --version vX.Y.Z OUT.tar.gz`
makes the root filesystem, `T5_BOARD=checkers618` with update key `arm-checkers618`. Nothing in that image
is optional: the build stops if a helper, a module or the wake word models are missing. Give the four files to
`release.ps1` as `-Checkers618Rootfs`, `-Checkers618Boot`, `-Checkers618Source` and `-Checkers618WifiSource`. They get the
same checks as the 2nd gen's and the same names, with `checkers618` for `cronos618`.

The Show 8 1st gen on Linux 6.18 (crown) is the same again: `BOARD=crown`, `boot-crown.img`,
`rootfs-modules-crown.tar.gz` and `tools/linux/crown618/build-rootfs.sh`, with update key `arm-crown618`. Its four files are
`-Crown618Rootfs`, `-Crown618Boot`, `-Crown618Source` and `-Crown618WifiSource`.

All three Shows share the tag `vX.Y.Z` and the one `echod-arm`: which board a unit is settles itself at
run time from the panel name in its kernel command line. What is per-board is the boot image, and each
goes on the same release under its own name, `-Boot` for the 2nd gen Show 5, `-CheckersBoot` for the
1st gen and `-CrownBoot` for the Show 8. Pass whichever changed; `release.ps1` copies the rest forward from the
newest earlier release whose signed manifest names them, after checking each against it. A boot image is signed into the manifest and checksummed like
everything else, and the script refuses one with an SSH key inside.

Do not give the Show 8 a tag of its own. A `crown-v*` tag would not trigger the workflow, and
`install-show.py` looks back through plain `vX.Y.Z` releases when a release carries no image for a
board, so a separate prefix would make it stop finding them.

For the root filesystem, `PREBUILT_DAEMON=bin/echod-arm tools/linux/deploy-rootfs.sh --out ... --version
v0.6.0` puts that same attested binary in it. The Dot (`git tag dot-v0.5.3`, then techo5-dot's
`release-dot.ps1 -PrebuiltArmDot`) and the Spot (`git tag spot-v0.3.0`, then `BUILD_TAGS=spot
PREBUILT_DAEMON=... deploy-rootfs.sh` and techo5-spot's `release-spot.ps1`) work the same way.

Every one of these runs `gh attestation verify --source-ref refs/tags/<tag>` on the binary itself and
refuses it unless CI built it from that release's own tag. A binary from a branch, or from a run
started by hand (stamped `v0.0.0-dev`), would report the wrong version once installed, and Home
Assistant would offer the update forever. Leaving out the prebuilt binaries still builds locally
exactly as before, for a quick local test release without pushing a tag first.

## Where things default

The inputs, the installers' work and their backups go into git-ignored folders in the checkout, and each
can be moved with an environment variable: `inputs/` (`TECHO5_INPUTS`), `build/` (`TECHO5_WORK`),
`backups/` (`TECHO5_BACKUPS`). The Linux builds work in folders of their own in your home directory, which
each script's header names (the root filesystem in `~/techo5-build`, `TECHO5_BUILD_DIR`; the Show kernel
in `~/kout`, `KOUT`).
`KERNEL_IMAGE` and `KERNEL` pick the boot image's kernel; `KEY` or `TECHO5_SSH_KEY` the SSH key
`deploy-rootfs.sh` uses (default `~/.ssh/id_ed25519`); `GO` and `PYTHON` the tools.
