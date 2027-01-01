<#
.SYNOPSIS
  Build a versioned daemon, write the update manifest, and publish a GitHub release.

.DESCRIPTION
  The daemon's built-in updater fetches
  https://github.com/HuskerMinion/techo5/releases/latest/download/manifest.json (stable) and
  installs the binary it names. This script produces both files and publishes them with gh.

.EXAMPLE
  .\tools\release.ps1 -Version v0.1.0 -Notes "First release: voice satellite on the Echo Show 5." -NoAgents
  .\tools\release.ps1 -Version v0.1.1 -Notes "..." -Prerelease -NoAgents
  .\tools\release.ps1 -Version v0.1.2 -Notes "..." -PrebuiltArm bin\echod-arm -PrebuiltArmDot bin\echod-arm-dot -Agents bin
#>
param(
    [Parameter(Mandatory)][ValidatePattern('^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$')][string]$Version,
    [Parameter(Mandatory)][string]$Notes,
    [switch]$Prerelease,
    [string]$Go = 'go',
    # A rootfs tarball (tools/linux/deploy-rootfs.sh builds one on the device under
    # /data/techo5-linux/); slot devices update from it, and it is published with the release.
    [string]$Rootfs = '',
    # The Echo Dot 2's rootfs tarball (techo5-dot: tools/linux/build-dot-rootfs.ps1). A Dot booting from
    # slots is offered a release only when it carries this; the Dot binary is built every time.
    [string]$DotRootfs = '',
    # The Echo Show 8 2nd gen (athena) rootfs tarball: deploy-rootfs.sh --out with
    # DEVICE_OVERLAY=tools/linux/athena/overlay EXTRA_PACKAGES=busybox-extras. athena runs the Show's
    # binary but boots this rootfs of its own, the same on both kernels it can run: TECHO5's mainline
    # one (the default) and Amazon's (install-athena.py --kernel amazon, with its vendor partition). It
    # is keyed arm-athena in the manifest and published as techo5-rootfs-athena-<version>.tar.gz. An athena is offered a
    # release only when it carries this; the other Shows never take it.
    [string]$AthenaRootfs = '',
    # The athena store image for new units (tools/linux/athena/mkstore.sh -k none, gzipped), published as
    # techo5-system-athena-<version>.img.gz and named in the signed manifest for install-athena.py.
    # Refused if it carries an SSH key.
    [string]$AthenaImage = '',
    # The athena boot image (tools/linux/athena/kernel/build.sh's boot-athena.img: TECHO5's mainline
    # kernel), published as techo5-boot-athena-<version>.img and named in the signed manifest for
    # install-athena.py. Refused unless check-boot.py passes it with its amp tuning slot empty: the
    # tuning is Amazon's and is filled in from each unit's own backup, never shipped.
    [string]$AthenaBoot = '',
    # The source of that kernel, for the GPL: build.sh's out/linux-<kver>-techo5-athena-source.tar.xz,
    # published as linux-<kver>-techo5-athena-<version>-source.tar.xz. Required whenever a kernel ships
    # (-AthenaBoot, which an athena rootfs carrying a kernel needs), and refused unless check-source.py
    # finds it the patched tree, with the configuration the boot image's kernel carries.
    [string]$AthenaKernelSource = '',
    # The Echo Show 8 2nd gen's U-Boot (the boot layer, opt-in; install-athena.py --boot-layer):
    # techo5-uboot-athena.bin and techo5-uboot-athena-source.tar.gz from the "Build release binaries"
    # workflow run for this release's tag (its uboot job, tools/linux/athena/uboot/build.sh). Each is
    # taken only once `gh attestation verify` confirms CI built it from refs/tags/$Version. The binary
    # is published as techo5-uboot-athena-<version>.bin, named in the signed manifest; the source,
    # for the GPL, as techo5-uboot-athena-<version>-source.tar.gz.
    [string]$AthenaUBoot = '',
    [string]$AthenaUBootSource = '',
    # The Echo Show 5 2nd gen (cronos) on TECHO5's Linux 6.18 kernel, optional and all three together:
    # -Cronos618Rootfs is tools/linux/cronos618/build-rootfs.sh's tarball (device.conf T5_BOARD=cronos618,
    # keyed arm-cronos618 in the manifest, published as techo5-rootfs-cronos618-<version>.tar.gz, carrying
    # -Cronos618Boot as usr/share/techo5/kernel/boot-cronos.img); -Cronos618Boot is tools/linux/mt8163/kernel/build.sh's
    # boot-cronos.img (BOARD=cronos, the release init: check-boot.py --system), published as
    # techo5-boot-cronos618-<version>.img; -Cronos618Source is its out/linux-<kver>-techo5-mt8163-source.tar.xz,
    # for the GPL, published as linux-<kver>-techo5-cronos618-<version>-source.tar.xz. A release without them leaves
    # the Show 5s on 6.18 where they are. No mic FPGA program is in any of them: it is cut from each unit's own
    # 4.9 kernel and never shipped. -Cronos618WifiSource is the same build's out/mt76x8_wlan-cronos-source.tar.xz,
    # the complete source of the MT7668 Wi-Fi module the rootfs carries (MediaTek's dual GPL-2.0/BSD driver with
    # TECHO5's GPL-2.0 patches), published as mt76x8-wlan-techo5-cronos618-<version>-source.tar.xz; all four together.
    [string]$Cronos618Rootfs = '',
    [string]$Cronos618Boot = '',
    [string]$Cronos618Source = '',
    [string]$Cronos618WifiSource = '',
    # The same four for the Echo Show 5 1st gen (checkers) on 6.18: tools/linux/checkers618/build-rootfs.sh's tarball
    # (T5_BOARD=checkers618, keyed arm-checkers618, carrying boot-checkers.img), and boot-checkers.img, the kernel
    # source and mt76x8_wlan-checkers-source.tar.xz of one build.sh run with BOARD=checkers. Published under the names
    # above with checkers618 for cronos618. All four together, and with or without the 2nd gen's.
    [string]$Checkers618Rootfs = '',
    [string]$Checkers618Boot = '',
    [string]$Checkers618Source = '',
    [string]$Checkers618WifiSource = '',
    # And for the Echo Show 8 1st gen (crown) on 6.18: tools/linux/crown618/build-rootfs.sh's tarball (T5_BOARD=crown618,
    # keyed arm-crown618, carrying boot-crown.img), and boot-crown.img, the kernel source and
    # mt76x8_wlan-crown-source.tar.xz of one build.sh run with BOARD=crown.
    [string]$Crown618Rootfs = '',
    [string]$Crown618Boot = '',
    [string]$Crown618Source = '',
    [string]$Crown618WifiSource = '',
    # The Skylight Calendar 15 rootfs tarball: deploy-rootfs.sh --out with
    # DEVICE_OVERLAY=tools/linux/skylight/overlay EXTRA_PACKAGES=busybox-extras KERNEL_IMAGE=<-SkylightBoot>.
    # The Show's binary on a rootfs of its own, keyed arm-skylight in the manifest and published as
    # techo5-rootfs-skylight-<version>.tar.gz. A Skylight is offered a release only when it carries this;
    # the Shows never take it.
    [string]$SkylightRootfs = '',
    # The Skylight's store image for new units (tools/linux/skylight/mkstore.sh -k none, with no -F: the
    # unit's own Wi-Fi and Bluetooth firmware go in at install, from its own vendor partition, never in a
    # release; gzipped), published as techo5-store-skylight-<version>.img.gz for install-skylight.py.
    [string]$SkylightStore = '',
    # The Skylight's boot image (tools/linux/skylight/kernel/build.sh's boot-skylight.img: TECHO5's
    # mainline kernel), published as techo5-boot-skylight-<version>.img. install-skylight.py writes it
    # into recovery, and the Skylight rootfs carries it for the kernel update.
    [string]$SkylightBoot = '',
    # The installer image (build.sh INSTALLER=1's boot-skylight-installer.img: the same kernel with
    # install.sh), published as techo5-installer-skylight-<version>.img.
    [string]$SkylightInstaller = '',
    # The source of that kernel, for the GPL: build.sh's out/linux-<kver>-techo5-skylight-source.tar.xz,
    # published as linux-<kver>-techo5-skylight-<version>-source.tar.xz.
    [string]$SkylightKernelSource = '',
    # install-skylight.py takes its images from the latest release, so a stable Show release without
    # them leaves new Skylights with nothing to install: it takes this switch to make one on purpose.
    [switch]$NoSkylight,
    # The Lenovo ThinkSmart View rootfs tarball: deploy-rootfs.sh --out with
    # DEVICE_OVERLAY=tools/linux/thinksmart/overlay KERNEL_IMAGE=<-ThinkSmartBoot>. The Show's binary on a
    # rootfs of its own, keyed arm-thinksmart in the manifest and published as
    # techo5-rootfs-thinksmart-<version>.tar.gz. Optional: a release without it leaves ThinkSmart Views
    # where they are.
    [string]$ThinkSmartRootfs = '',
    # The kernel that rootfs carries (tools/linux/thinksmart/kernel/build.sh's boot-thinksmart.img),
    # published as techo5-boot-thinksmart-<version>.img, and its source for the GPL (build.sh's
    # linux-<kver>-techo5-thinksmart-source.tar.xz, published as
    # linux-<kver>-techo5-thinksmart-<version>-source.tar.xz). Both go with -ThinkSmartRootfs.
    [string]$ThinkSmartBoot = '',
    [string]$ThinkSmartKernelSource = '',
    # The ThinkSmart View's system image for new units (tools/linux/thinksmart/mkimage.sh, from a store
    # made with mkstore.sh -k none and no -F: the unit makes its Wi-Fi, Bluetooth and GPU firmware from its
    # own partitions, and install-thinksmart.py brings the speaker's table from its own stock kernel, so
    # nothing of the vendor's is in a release; gzipped), published as
    # techo5-system-thinksmart-<version>.img.gz for install-thinksmart.py. Goes with -ThinkSmartRootfs.
    [string]$ThinkSmartSystem = '',
    # The lk2nd install-thinksmart.py writes into boot (tools/linux/thinksmart/lk2nd/build.sh: signed, no
    # QCDT, which the board's stock bootloader needs and lk2nd's own release images are not), published as
    # techo5-lk2nd-thinksmart-<version>.img and named in the signed manifest. Goes with -ThinkSmartSystem.
    # Its source goes with it (build.sh's lk2nd-<tag>-source.tar.gz: the image carries GPL-2.0 parts),
    # published as lk2nd-<tag>-techo5-thinksmart-<version>-source.tar.gz.
    [string]$ThinkSmartLk2nd = '',
    [string]$ThinkSmartLk2ndSource = '',
    # The ThinkSmart View's files come from techo5-lenovo's release of this same version, published first
    # (its tools/release-lenovo.py), instead of from the six parameters above. This release's signed manifest then
    # names them at their addresses there, so a View that asks this repository keeps getting its updates and an
    # older checkout's install-thinksmart.py its images. Without either, ThinkSmart Views stay where they are.
    [switch]$Lenovo,
    # The release signing key (ed25519 seed, base64). Devices take a manifest only with its signature, so
    # a release cannot be published without it. Keep it off every repository and backed up: $env:TECHO5_SIGN_KEY.
    [string]$SignKey = $env:TECHO5_SIGN_KEY,
    # A boot image built with build-image.sh --no-key, published as techo5-boot-<version>.img for new
    # units (docs/install.md). Refused if it carries an SSH key.
    [string]$Boot = '',
    # The same, built for the Echo Show 5 1st gen (checkers), published as
    # techo5-boot-checkers-<version>.img. That generation's kernel and device tree are its own, so
    # install-show.py looks for this name on a checkers unit and falls back to the newest earlier
    # release carrying one. Attach it here rather than by hand: an image uploaded any other way is
    # missing from the signed manifest, and the installer will not use a boot image the release key
    # has not vouched for.
    [string]$CheckersBoot = '',
    # The same again for the Echo Show 8 (crown), published as techo5-boot-crown-<version>.img. It
    # runs the same kernel commit as both Show 5 generations but its own configuration and device
    # trees, so it needs an image of its own; install-show.py looks for this name on a crown unit and
    # falls back to the newest earlier release carrying one. Attach it here rather than by hand, for
    # the reason above.
    [string]$CrownBoot = '',
    # Pre-built binaries from the "Build release binaries" GitHub Actions workflow run for this release's
    # tag (git tag $Version; git push origin $Version). When both are given, the local build is skipped
    # and these are signed as-is, so the release ships exactly what CI attested — but only once
    # `gh attestation verify` confirms CI built them from refs/tags/$Version: a binary built from a
    # branch or by hand is stamped with another version, and Home Assistant would then offer the
    # update forever after it was installed.
    [string]$PrebuiltArm = '',
    [string]$PrebuiltArmDot = '',
    # The folder of TECHO5 Deck agent binaries from the same workflow run (techo5-deck-windows-amd64.exe
    # and the rest). Each is checked against CI's attestation for this tag, named in the signed
    # manifest, and published under its own name, so a link to the latest release's file never changes.
    [string]$Agents = '',
    # A Show release without the agents breaks every link to the latest release's agent files, so it
    # takes this switch to make one on purpose.
    [switch]$NoAgents,
    # The sources of the programs the images carry built from others' sources (FFmpeg, Shairport Sync,
    # nqptp, librespot; NOTICE), from tools/linux/third-party-sources.sh: their licenses want the source
    # beside the binaries, so every release attaches it, as techo5-third-party-sources-<version>.tar.gz.
    [string]$ThirdPartySources = '',
    # The techo5-addons checkout the add-on catalog is signed from (tools/sign-catalog.ps1 -Catalog).
    # Empty is $env:TECHO5_ADDONS, then techo5-addons beside this checkout, then E:\projects\techo5-addons.
    [string]$AddonCatalog = '',
    # Passed on to sign-catalog.ps1 as -FirstFormat2: the one release whose catalog signing first
    # publishes catalog-v2.json beside catalog.json. Refused there once catalog-v2.json is published.
    [switch]$FirstFormat2Catalog,
    # Ship a root filesystem although the Tailscale check (tools/check-tailscale-pin.py) says stop: the
    # pinned version is two or more stable series behind Tailscale's latest, a Tailscale security
    # bulletin is newer than the pinned release while a newer release is out, the check could not reach
    # GitHub or tailscale.com, or an image's tailscaled is not a build of the pinned version. Each
    # reason is printed as overridden.
    [switch]$AllowStaleTailscale
)
$ErrorActionPreference = 'Stop'
if (-not $ThirdPartySources -or -not (Test-Path $ThirdPartySources)) {
    throw "no -ThirdPartySources archive: build it with tools/linux/third-party-sources.sh $Version"
}
if (-not $Agents -and -not $NoAgents) {
    throw "no -Agents folder: the docs link to the latest release's TECHO5 Deck agent files (pass -NoAgents to release without them)"
}
if (($PrebuiltArm -and -not $PrebuiltArmDot) -or ($PrebuiltArmDot -and -not $PrebuiltArm)) {
    throw "PrebuiltArm and PrebuiltArmDot must be given together"
}
# install-athena.py's default install writes both the store image and the boot image from the same
# release: one without the other would leave new units with nothing to install.
if (($AthenaImage -and -not $AthenaBoot) -or ($AthenaBoot -and -not $AthenaImage)) {
    throw "AthenaImage and AthenaBoot must be given together: install-athena.py needs both from one release"
}
# A Show on 6.18 ships whole or not at all: its rootfs carries the boot image's kernel and modules, and a kernel
# is published only with its source (the GPL). Fpga is the mic program each unit's own 4.9 kernel holds, which no
# release may carry (tools/linux/mt8163/kernel/extract_fpga.py KNOWN).
$show618 = @(
    [pscustomobject]@{ Dev = 'cronos'; Opt = 'Cronos618'; Rootfs = $Cronos618Rootfs; Boot = $Cronos618Boot
        Source = $Cronos618Source; WifiSource = $Cronos618WifiSource; SourceName = ''; RootfsNamed = ''
        Fpga = 'i2s_to_spi_4ch_v208.bin'; FpgaSize = 30962; FpgaSha = '0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b' },
    [pscustomobject]@{ Dev = 'checkers'; Opt = 'Checkers618'; Rootfs = $Checkers618Rootfs; Boot = $Checkers618Boot
        Source = $Checkers618Source; WifiSource = $Checkers618WifiSource; SourceName = ''; RootfsNamed = ''
        Fpga = 'i2s_to_spi_4ch_v193.bin'; FpgaSize = 30961; FpgaSha = 'd0afcb0543f09040e75c4176b36adaf3367e060c71d21b3b9de792d5823ee145' },
    [pscustomobject]@{ Dev = 'crown'; Opt = 'Crown618'; Rootfs = $Crown618Rootfs; Boot = $Crown618Boot
        Source = $Crown618Source; WifiSource = $Crown618WifiSource; SourceName = ''; RootfsNamed = ''
        Fpga = 'i2s_to_spi_6ch_v183.bin'; FpgaSize = 30964; FpgaSha = '58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8' }
)
foreach ($b6 in $show618) {
    if (@(@($b6.Rootfs, $b6.Boot, $b6.Source, $b6.WifiSource) | Where-Object { $_ }).Count -notin 0, 4) {
        throw "$($b6.Opt)Rootfs, $($b6.Opt)Boot, $($b6.Opt)Source and $($b6.Opt)WifiSource go together: the rootfs carries the boot image's kernel and modules, and the kernel and the Wi-Fi module are published only with their source (the GPL)"
    }
}
$show618 = @($show618 | Where-Object { $_.Rootfs })
# A root filesystem must not carry LineageOS's vendor tree: it is Amazon's and the chip makers', not ours to
# publish. Each unit mounts its own (tools/linux/rootfs/etc/techo5/boot.sh).
foreach ($t in @($Rootfs, $AthenaRootfs, $SkylightRootfs, $ThinkSmartRootfs, $Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs) | Where-Object { $_ }) {
    if (& tar -tzf $t | Where-Object { $_ -match '^(\./)?vendor/.' } | Select-Object -First 1) { throw "$t carries a vendor tree; build it without VENDOR_TGZ" }
    # Nor a development kernel's modules and firmware (mkrootfs.sh's inputs/kernel.tar.gz): a released
    # rootfs has no lib/modules, and lib/firmware holds only wireless-regdb's regulatory database, which
    # the mainline kernels read from there.
    if ($t -in @($Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs)) {
        # Its kernel's modules are its own (checked below against the boot image's build); lib/firmware is held to
        # the regulatory database as everywhere else.
        if (& tar -tzf $t | Where-Object { $_ -match '^(\./)?lib/firmware/.' -and $_ -notmatch '^(\./)?lib/firmware/regulatory\.db(\.p7s)?$' } | Select-Object -First 1) { throw "$t carries firmware besides the regulatory database" }
        continue
    }
    if (& tar -tzf $t | Where-Object { $_ -match '^(\./)?lib/(modules|firmware)/.' -and $_ -notmatch '^(\./)?lib/firmware/regulatory\.db(\.p7s)?$' } | Select-Object -First 1) { throw "$t carries kernel modules or firmware; build it without inputs/kernel.tar.gz" }
}
# The plain -Rootfs is the one every Show without a rootfs of its own updates from: a board's own
# (T5_BOARD in its device.conf, from the athena or Skylight overlay), or one carrying a kernel for the
# kernel update (usr/share/techo5/kernel/), would be offered to all of them.
if ($Rootfs) {
    $board = @(& tar -xzOf $Rootfs ./etc/techo5/device.conf 2>$null) -match '^T5_BOARD=' | Select-Object -Last 1
    if ($board) { throw "$Rootfs is a board's own rootfs (device.conf: '$board'), not the Shows': pass it as -AthenaRootfs, -SkylightRootfs, -ThinkSmartRootfs, -Cronos618Rootfs, -Checkers618Rootfs or -Crown618Rootfs" }
    if (& tar -tzf $Rootfs | Where-Object { $_ -match '^(\./)?usr/share/techo5/kernel/.' } | Select-Object -First 1) {
        throw "$Rootfs carries a kernel (usr/share/techo5/kernel/), which the Shows' rootfs never does: build it without KERNEL_IMAGE"
    }
}
# The Skylight and the ThinkSmart View run the Shows' binary: their rootfs must carry the same one as the
# Shows' in this release.
foreach ($own in @($SkylightRootfs, $ThinkSmartRootfs, $Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs) | Where-Object { $_ -and $Rootfs }) {
    $cmp = Join-Path ([System.IO.Path]::GetTempPath()) "techo5-release-$PID"
    try {
        $sums = foreach ($t in @($Rootfs, $own)) {
            $d = Join-Path $cmp ([guid]::NewGuid().ToString('n'))
            New-Item -ItemType Directory -Force $d | Out-Null
            & tar -xzf $t -C $d ./usr/local/bin/techo5
            if ($LASTEXITCODE -ne 0) { throw "$t has no usr/local/bin/techo5" }
            (Get-FileHash -Algorithm SHA256 (Join-Path $d 'usr/local/bin/techo5')).Hash
        }
        if ($sums[0] -ne $sums[1]) { throw "$Rootfs and $own carry different usr/local/bin/techo5: build both from the same tree" }
    } finally { Remove-Item -Recurse -Force $cmp -ErrorAction SilentlyContinue }
}
# The video decoder. Every rootfs carries the same 32-bit ffmpeg as usr/local/bin/techo5-ffmpeg
# (bin/techo5-ffmpeg-arm, tools/linux/build-ffmpeg.sh). athena's and the Skylight's also carry the same
# static aarch64 build as usr/local/bin/techo5-ffmpeg64 (bin/techo5-ffmpeg-arm64,
# tools/linux/build-ffmpeg-arm64.sh), with H.265, VP8 and VP9, which the daemon runs on their 64-bit
# kernels; the Shows' rootfs never carries it.
$ffWants = @()
if ($Rootfs) { $ffWants += , @($Rootfs, $false) }
if ($AthenaRootfs) { $ffWants += , @($AthenaRootfs, $true) }
if ($SkylightRootfs) { $ffWants += , @($SkylightRootfs, $true) }
if ($ThinkSmartRootfs) { $ffWants += , @($ThinkSmartRootfs, $true) }
foreach ($b6 in $show618) { $ffWants += , @($b6.Rootfs, $true) }
if ($ffWants.Count) {
    $ffDir = Join-Path ([System.IO.Path]::GetTempPath()) "techo5-ffmpeg-$PID"
    try {
        $ff32 = @{}; $ff64 = @{}
        foreach ($w in $ffWants) {
            $t, $want64 = $w
            $d = Join-Path $ffDir ([guid]::NewGuid().ToString('n'))
            New-Item -ItemType Directory -Force $d | Out-Null
            $names = @(& tar -tzf $t) -replace '^\./', ''
            if ($names -notcontains 'usr/local/bin/techo5-ffmpeg') { throw "$t has no usr/local/bin/techo5-ffmpeg: build it with bin/techo5-ffmpeg-arm (tools/linux/build-ffmpeg.sh)" }
            & tar -xzf $t -C $d ./usr/local/bin/techo5-ffmpeg
            if ($LASTEXITCODE -ne 0) { throw "${t}: usr/local/bin/techo5-ffmpeg could not be read" }
            $ff32[$t] = (Get-FileHash -Algorithm SHA256 (Join-Path $d 'usr/local/bin/techo5-ffmpeg')).Hash
            $has64 = $names -contains 'usr/local/bin/techo5-ffmpeg64'
            if ($want64 -and -not $has64) { throw "$t has no usr/local/bin/techo5-ffmpeg64: build bin/techo5-ffmpeg-arm64 (tools/linux/build-ffmpeg-arm64.sh) before deploy-rootfs.sh" }
            if (-not $want64 -and $has64) { throw "$t carries usr/local/bin/techo5-ffmpeg64, which only the rootfs of athena, the Skylight, the ThinkSmart View and the Shows on 6.18 do" }
            if (-not $want64) { continue }
            & tar -xzf $t -C $d ./usr/local/bin/techo5-ffmpeg64
            if ($LASTEXITCODE -ne 0) { throw "${t}: usr/local/bin/techo5-ffmpeg64 could not be read" }
            $f = Join-Path $d 'usr/local/bin/techo5-ffmpeg64'
            $b = [System.IO.File]::ReadAllBytes($f)
            # An ELF64 for AArch64 (e_machine 183) with no program interpreter (PT_INTERP, 3): static, since
            # nothing of the 32-bit userspace can be linked to it.
            $elf = $b.Length -gt 64 -and $b[0] -eq 0x7f -and $b[1] -eq 0x45 -and $b[2] -eq 0x4c -and $b[3] -eq 0x46 -and $b[4] -eq 2 -and [BitConverter]::ToUInt16($b, 18) -eq 183
            $interp = $false
            if ($elf) {
                $phoff = [BitConverter]::ToUInt64($b, 32); $phsize = [BitConverter]::ToUInt16($b, 54); $phnum = [BitConverter]::ToUInt16($b, 56)
                for ($i = 0; $i -lt $phnum; $i++) { if ([BitConverter]::ToUInt32($b, [int]($phoff + $i * $phsize)) -eq 3) { $interp = $true } }
            }
            if (-not $elf -or $interp) { throw "$t carries a usr/local/bin/techo5-ffmpeg64 that is not a static aarch64 binary" }
            # What the daemon looks for to know the decoders are in it (feature/video, proc.go).
            $text = [System.Text.Encoding]::ASCII.GetString($b)
            foreach ($m in @('Two slices reporting being the first in the same frame', 'Discarding interframe without a prior keyframe!', 'Invalid compressed header size')) {
                if (-not $text.Contains($m)) { throw "$t carries a usr/local/bin/techo5-ffmpeg64 without H.265, VP8 or VP9 (no '$m')" }
            }
            $ff64[$t] = (Get-FileHash -Algorithm SHA256 $f).Hash
        }
        if (@($ff32.Values | Sort-Object -Unique).Count -gt 1) { throw "the rootfs tarballs carry different usr/local/bin/techo5-ffmpeg: build them all with the same bin/techo5-ffmpeg-arm" }
        if (@($ff64.Values | Sort-Object -Unique).Count -gt 1) { throw "$(@($ff64.Keys) -join ', ') carry different usr/local/bin/techo5-ffmpeg64: build them all with the same bin/techo5-ffmpeg-arm64" }
        foreach ($t in $ff64.Keys) { Write-Host "== ${t}: ffmpeg64 sha256 $($ff64[$t].ToLower())" }
    } finally { Remove-Item -Recurse -Force $ffDir -ErrorAction SilentlyContinue }
}
# Each Show rootfs says which board it is for (etc/techo5/device.conf, T5_BOARD); the athena store
# installs only athena's.
if ($AthenaRootfs) {
    $board = (& tar -xzOf $AthenaRootfs ./etc/techo5/device.conf) -match '^T5_BOARD=' | Select-Object -Last 1
    if ($board -ne 'T5_BOARD=athena') { throw "$AthenaRootfs is not an athena rootfs (device.conf: '$board'); build it with DEVICE_OVERLAY=tools/linux/athena/overlay" }
    # The athena rootfs carries the kernel it was tested with, which goes to the boot partition once
    # the slot is good (echod/internal/update/kernel). It must be this release's boot image: another
    # would move a freshly installed unit to a different kernel five minutes after its first boot.
    $kernelSum = & tar -xzOf $AthenaRootfs ./usr/share/techo5/kernel/boot-athena.img.sha256 2>$null
    if ($AthenaBoot) {
        if (-not $kernelSum) { throw "$AthenaRootfs carries no kernel: build it with KERNEL_IMAGE=$AthenaBoot (deploy-rootfs.sh), or updates never bring units this kernel" }
        $want = (Get-FileHash -Algorithm SHA256 $AthenaBoot).Hash.ToLower()
        $got = (("$kernelSum".Trim()) -split '\s+')[0].ToLower()
        if ($got -ne $want) { throw "$AthenaRootfs carries kernel $got, but -AthenaBoot is ${want}: build the rootfs with KERNEL_IMAGE=$AthenaBoot" }
    } elseif ($kernelSum) {
        # Units would move to a kernel this release neither publishes nor gives the source of, and new
        # installs would start on an older one.
        throw "$AthenaRootfs carries a kernel but this release publishes no -AthenaBoot: give the boot image it was built with (and -AthenaKernelSource)"
    } else {
        Write-Warning "$AthenaRootfs carries no kernel: updates leave each unit's kernel as it is"
    }
    # The GPU helper and its Mesa (tools/gpu/build.sh, tools/linux/build-mesa.sh) ship together, with
    # Mesa's licenses: without them every unit falls back to drawing on the cores, so a release says so.
    $names = @(& tar -tzf $AthenaRootfs) -replace '^\./', ''
    $gpu = $names -contains 'usr/local/bin/techo5-gpu'
    $mesa = [bool]($names | Where-Object { $_ -match '^usr/lib/libgallium-.*\.so$' } | Select-Object -First 1)
    $mesaLicense = $names -contains 'usr/share/licenses/mesa/MIT'
    if ($gpu -ne $mesa) { throw "$AthenaRootfs carries the GPU helper or Mesa without the other: build both (bin/techo5-gpu-arm, bin/techo5-mesa-arm.tar.gz)" }
    if ($gpu -and -not $mesaLicense) { throw "$AthenaRootfs carries Mesa without its licenses (usr/share/licenses/mesa)" }
    if (-not $gpu) { throw "$AthenaRootfs has no GPU helper: build bin/techo5-gpu-arm and bin/techo5-mesa-arm.tar.gz before deploy-rootfs.sh" }
    # The JPEG decoder (tools/jpeg/build.sh) carries libjpeg-turbo, whose licenses go with it: without it
    # every unit decodes its pictures in the daemon, so a release says so.
    $jpeg = $names -contains 'usr/local/bin/techo5-jpeg'
    if (-not $jpeg) { throw "$AthenaRootfs has no JPEG decoder: build bin/techo5-jpeg-arm (tools/jpeg/build.sh) before deploy-rootfs.sh" }
    if (-not ($names -contains 'usr/share/licenses/libjpeg-turbo/LICENSE.md' -and $names -contains 'usr/share/licenses/libjpeg-turbo/README.ijg')) {
        throw "$AthenaRootfs carries the JPEG decoder without libjpeg-turbo's licenses (usr/share/licenses/libjpeg-turbo)"
    }
}
# Each Show on 6.18 (tools/linux/cronos618, checkers618, crown618): its own board, key and kernel, with athena's GPU helper
# over plain Mesa (panfrost) and the 64-bit ffmpeg, but no JPEG decoder; and never the mic FPGA program.
foreach ($b6 in $show618) {
    $dev6, $opt6 = $b6.Dev, $b6.Opt
    $rootfs6, $boot6, $source6, $wifi6 = $b6.Rootfs, $b6.Boot, $b6.Source, $b6.WifiSource
    $board = @(& tar -xzOf $rootfs6 ./etc/techo5/device.conf) -match '^T5_BOARD=' | Select-Object -Last 1
    if ($board -ne "T5_BOARD=${dev6}618") { throw "$rootfs6 is not a ${dev6}618 rootfs (device.conf: '$board'); build it with tools/linux/${dev6}618/build-rootfs.sh" }
    $key = @(& tar -xzOf $rootfs6 ./etc/techo5/device.conf) -match '^T5_ROOTFS_KEY=' | Select-Object -Last 1
    if ($key -ne "T5_ROOTFS_KEY=arm-${dev6}618") { throw "$rootfs6 asks for update key '$key', not arm-${dev6}618: units on 6.18 would never take it" }
    # The kernel it carries is this release's boot image (the update writes it with the slot).
    $kernelSum = & tar -xzOf $rootfs6 "./usr/share/techo5/kernel/boot-$dev6.img.sha256" 2>$null
    if (-not $kernelSum) { throw "$rootfs6 carries no kernel: build it with KERNEL_IMAGE=$boot6 (tools/linux/${dev6}618/build-rootfs.sh); the modules in the slot fit only that kernel" }
    $want = (Get-FileHash -Algorithm SHA256 $boot6).Hash.ToLower()
    $got = (("$kernelSum".Trim()) -split '\s+')[0].ToLower()
    if ($got -ne $want) { throw "$rootfs6 carries kernel $got, but -${opt6}Boot is ${want}: build the rootfs with KERNEL_IMAGE=$boot6" }
    # The image itself, not only the .sha256 beside it: the update writes these bytes to the boot partition.
    $carriedImg = Join-Path ([System.IO.Path]::GetTempPath()) ("techo5-${dev6}618-" + [guid]::NewGuid())
    New-Item -ItemType Directory -Path $carriedImg | Out-Null
    try {
        & tar -xzf $rootfs6 -C $carriedImg "./usr/share/techo5/kernel/boot-$dev6.img"
        if ($LASTEXITCODE -ne 0) { throw "${rootfs6}: usr/share/techo5/kernel/boot-$dev6.img could not be read" }
        $gotImg = (Get-FileHash -Algorithm SHA256 (Join-Path $carriedImg "usr/share/techo5/kernel/boot-$dev6.img")).Hash.ToLower()
    } finally { Remove-Item -Recurse -Force $carriedImg }
    if ($gotImg -ne $want) { throw "$rootfs6 carries a boot-$dev6.img of $gotImg, not -${opt6}Boot's ${want} (its .sha256 says otherwise)" }
    $names = @(& tar -tzf $rootfs6) -replace '^\./', ''
    foreach ($n in "usr/share/techo5/kernel/boot-$dev6.img", 'etc/techo5/kernel-release', 'etc/techo5/kernel-build', 'usr/local/bin/techo5',
        'usr/local/bin/techo5-vdec', 'usr/local/lib/techo5/pryon_stream', 'usr/local/lib/techo5/vendorwake-exec') {
        if ($names -notcontains $n) { throw "$rootfs6 has no ${n}: build it with tools/linux/${dev6}618/build-rootfs.sh (MODULES_TGZ and KERNEL_IMAGE of one kernel build)" }
    }
    # The hardware video decoder runs as its own user (mkrootfs.sh adds it): without it video falls back to the processor.
    if (-not (@(& tar -xzOf $rootfs6 ./etc/passwd) -match '^techo5-vdec:')) { throw "$rootfs6 has no techo5-vdec user: build it with tools/linux/${dev6}618/build-rootfs.sh" }
    # Its modules are of the boot image's build (deploy-rootfs.sh checks this too).
    $bid = @(python -I (Join-Path $PSScriptRoot 'linux/mt8163/kernel/kernel-build-id.py') $boot6)[0]
    $mid = (@(& tar -xzOf $rootfs6 ./etc/techo5/kernel-build) | Select-Object -First 1)
    if (-not $bid -or "$mid".Trim() -ne "$bid".Trim()) { throw "$rootfs6 holds modules of kernel build '$mid', but -${opt6}Boot is build '$bid'" }
    $gpu = $names -contains 'usr/local/bin/techo5-gpu'
    $mesa = [bool]($names | Where-Object { $_ -match '^usr/lib/libgallium-.*\.so$' } | Select-Object -First 1)
    if ($gpu -ne $mesa) { throw "$rootfs6 carries the GPU helper or Mesa without the other: build both (bin/techo5-gpu-arm, bin/techo5-mesa-arm.tar.gz)" }
    if (-not $gpu) { throw "$rootfs6 has no GPU helper: build bin/techo5-gpu-arm and bin/techo5-mesa-arm.tar.gz before deploy-rootfs.sh" }
    if ($names -notcontains 'usr/share/licenses/mesa/MIT') { throw "$rootfs6 carries Mesa without its licenses (usr/share/licenses/mesa)" }
    if ($names -contains 'usr/local/bin/techo5-jpeg') { throw "$rootfs6 carries the JPEG decoder, which only athena's rootfs does" }
    if ($names -notcontains 'usr/share/licenses/wireless-regdb/LICENSE' -and -not ($names | Where-Object { $_ -match '^usr/share/licenses/wireless-regdb/.' } | Select-Object -First 1)) {
        throw "$rootfs6 carries the regulatory database without its license (usr/share/licenses/wireless-regdb)"
    }
    # The mic FPGA program (i2s_to_spi_*.bin) is cut from each unit's own 4.9 kernel and never
    # shipped (install-fpga-fw.sh): refuse its name, and any file of its size or its hash, in the rootfs.
    $fpgaNames = @($names | Where-Object { $_ -match '(?i)i2s_to_spi|(^|/)fpga[^/]*\.bin$|(^|/)lib/firmware/[^/]*fpga' })
    if ($fpgaNames) { throw "$rootfs6 carries the mic FPGA program ($($fpgaNames -join ', ')): it is extracted from each unit's own 4.9 kernel and never shipped" }
    $fpgaScan = "import sys,tarfile,hashlib`nfor m in tarfile.open(sys.argv[1]):`n    if m.isfile() and m.size == $($b6.FpgaSize) and hashlib.sha256(tarfile.open(sys.argv[1]).extractfile(m).read()).hexdigest() == '$($b6.FpgaSha)':`n        print(m.name); sys.exit(1)"
    python -I -c $fpgaScan $rootfs6
    if ($LASTEXITCODE -ne 0) { throw "$rootfs6 carries the mic FPGA program: it is extracted from each unit's own 4.9 kernel and never shipped" }
}
foreach ($t in @($Rootfs, $SkylightRootfs, $ThinkSmartRootfs) | Where-Object { $_ }) {
    $names = @(& tar -tzf $t) -replace '^\./', ''
    if ($names -contains 'usr/local/bin/techo5-jpeg') { throw "$t carries the JPEG decoder, which only athena's rootfs does" }
}
if ($ThinkSmartRootfs) {
    $names = @(& tar -tzf $ThinkSmartRootfs) -replace '^\./', ''
    if ($names -contains 'usr/local/bin/techo5-gpu') { throw "$ThinkSmartRootfs carries the GPU helper, which the ThinkSmart View's rootfs does not" }
}
# The Shows' and the Spot's rootfs (-Rootfs) carry the GPU helper over the Mesa with the kbase backend
# (build-mesa.sh --kbase: their Mali-T720 is behind Arm's kbase driver); athena's and the Skylight's
# over plain Mesa (panfrost in their kernels). Each with Mesa's licenses, and the right Mesa for its board:
# the kbase backend's own message is in the one libgallium and not the other.
$kbaseMark = 'kbase: the driver speaks UK'
# Objects, not two-element arrays: one array left alone by Where-Object would come out unwrapped, and
# foreach would walk its two elements as if they were two rootfs.
$gpuRootfs = @(
    [pscustomobject]@{ Path = $Rootfs; Kbase = $true },
    [pscustomobject]@{ Path = $AthenaRootfs; Kbase = $false },
    [pscustomobject]@{ Path = $SkylightRootfs; Kbase = $false },
    [pscustomobject]@{ Path = $Cronos618Rootfs; Kbase = $false },
    [pscustomobject]@{ Path = $Checkers618Rootfs; Kbase = $false },
    [pscustomobject]@{ Path = $Crown618Rootfs; Kbase = $false }
) | Where-Object { $_.Path }
foreach ($pair in $gpuRootfs) {
    $t, $wantKbase = $pair.Path, $pair.Kbase
    $names = @(& tar -tzf $t) -replace '^\./', ''
    $gpu = $names -contains 'usr/local/bin/techo5-gpu'
    $lib = $names | Where-Object { $_ -match '^usr/lib/libgallium-.*\.so$' } | Select-Object -First 1
    if ($gpu -ne [bool]$lib) { throw "$t carries the GPU helper or Mesa without the other" }
    if (-not $gpu) { throw "$t has no GPU helper: build bin/techo5-gpu-arm and the board's Mesa before deploy-rootfs.sh" }
    if (-not ($names -contains 'usr/share/licenses/mesa/MIT')) { throw "$t carries Mesa without its licenses (usr/share/licenses/mesa)" }
    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("techo5-mesa-" + [guid]::NewGuid())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        & tar -xzf $t -C $tmp "./$lib" 2>$null
        if ($LASTEXITCODE -ne 0) { & tar -xzf $t -C $tmp $lib }
        $hasKbase = [bool](Select-String -Path (Join-Path $tmp $lib) -SimpleMatch $kbaseMark -Quiet)
    } finally { Remove-Item -Recurse -Force $tmp }
    if ($hasKbase -ne $wantKbase) {
        if ($wantKbase) { throw "$t carries Mesa without the kbase backend: build it with tools/linux/build-mesa.sh --kbase" }
        throw "$t carries the kbase Mesa, which is for the Shows and the Spot: build plain tools/linux/build-mesa.sh"
    }
}
# U-Boot likewise: published only with its source, both from CI.
if (($AthenaUBoot -and -not $AthenaUBootSource) -or ($AthenaUBootSource -and -not $AthenaUBoot)) {
    throw "AthenaUBoot and AthenaUBootSource go together: U-Boot is published only with its source (the GPL)"
}
if ($AthenaUBoot -and -not $AthenaBoot) {
    throw "-AthenaUBoot needs -AthenaBoot: install-athena.py packs U-Boot into that release's boot image"
}
# A kernel is published only with its source (the GPL), and the source must be what built it.
if ($AthenaBoot -and -not $AthenaKernelSource) {
    throw "-AthenaBoot needs -AthenaKernelSource: build.sh's out/linux-<kver>-techo5-athena-source.tar.xz, for the GPL"
}
if ($AthenaKernelSource -and -not $AthenaBoot) { throw "-AthenaKernelSource goes with the -AthenaBoot it is the source of" }
foreach ($b6 in $show618) {
    $dev6, $opt6 = $b6.Dev, $b6.Opt
    $rootfs6, $boot6, $source6, $wifi6 = $b6.Rootfs, $b6.Boot, $b6.Source, $b6.WifiSource
    # A Show's 6.18 kernel is build.sh's BOARD=cronos, checkers or crown: its hardening baseline is the LLVM one or the GCC one.
    $kdir = Join-Path $PSScriptRoot 'linux/mt8163/kernel'
    $chk = @((Join-Path $kdir 'check-source.py'))
    $cfg = Join-Path (Split-Path -Parent (Resolve-Path $boot6)) 'kernel.config'
    if (Test-Path -LiteralPath $cfg -PathType Leaf) { $chk += @('--config', $cfg) }
    $out = $null
    foreach ($bl in "hardening-baseline-$dev6-llvm.json", "hardening-baseline-$dev6.json") {
        $out = @(python @chk --baseline (Join-Path $kdir $bl) $source6 $boot6)
        if ($LASTEXITCODE -eq 0) { break }
    }
    $out | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw "$source6 is not the source of $boot6 (check-source.py)" }
    $kver = ($out | Where-Object { $_ -match '^kver (\d+\.\d+\.\d+)$' } | Select-Object -Last 1) -replace '^kver ', ''
    if (-not $kver) { throw "check-source.py named no kernel version" }
    $b6.SourceName = "linux-$kver-techo5-${dev6}618-$Version-source.tar.xz"
    # The Wi-Fi module's source is the source of the very module the rootfs carries: its README.TECHO5 names the
    # module's sha256, and the rootfs carries the module's notice.
    $wifiReadme = @(& tar -xJOf $wifi6 "mt76x8_wlan-$dev6-source/README.TECHO5" 2>$null)
    if (-not $wifiReadme) { throw "$wifi6 is not build.sh's mt76x8_wlan-$dev6-source.tar.xz (no README.TECHO5)" }
    if (-not (@(& tar -tJf $wifi6) | Where-Object { $_ -match "^mt76x8_wlan-$dev6-source/driver/os/linux/gl_init\.c$" })) { throw "$wifi6 holds no driver tree" }
    $wantMod = (($wifiReadme | Where-Object { $_ -match '^module sha256: ' } | Select-Object -First 1) -replace '^module sha256: ', '').Trim().ToLower()
    $modDir = Join-Path ([System.IO.Path]::GetTempPath()) ("techo5-wifi-" + [guid]::NewGuid())
    New-Item -ItemType Directory -Path $modDir | Out-Null
    try {
        # The module's name read from the listing, then extracted by that exact name: no --wildcards, which
        # Windows' tar (bsdtar) does not take.
        $koName = @(& tar -tzf $rootfs6) | Where-Object { $_ -match '^(\./)?lib/modules/[^/]+/extra/mt76x8_wlan\.ko$' } | Select-Object -First 1
        if (-not $koName) { throw "$rootfs6 carries no lib/modules/<release>/extra/mt76x8_wlan.ko" }
        & tar -xzf $rootfs6 -C $modDir $koName ./usr/share/licenses/mt76x8_wlan/LICENSE
        if ($LASTEXITCODE -ne 0) { throw "${rootfs6}: its mt76x8_wlan.ko or usr/share/licenses/mt76x8_wlan/LICENSE could not be read" }
        $ko = Get-ChildItem -Recurse -File -Path (Join-Path $modDir 'lib') -Filter mt76x8_wlan.ko | Select-Object -First 1
        $gotMod = (Get-FileHash -Algorithm SHA256 $ko.FullName).Hash.ToLower()
    } finally { Remove-Item -Recurse -Force $modDir }
    if (-not $wantMod -or $gotMod -ne $wantMod) { throw "$rootfs6 carries mt76x8_wlan.ko $gotMod, but $wifi6 is the source of ${wantMod}: both from one kernel build" }
}
$athenaSourceName = $null
if ($AthenaKernelSource) {
    $chk = @((Join-Path $PSScriptRoot 'linux/athena/kernel/check-source.py'))
    # build.sh's kernel.config beside the image is compared too, when it is there.
    $cfg = Join-Path (Split-Path -Parent (Resolve-Path $AthenaBoot)) 'kernel.config'
    if (Test-Path -LiteralPath $cfg -PathType Leaf) { $chk += @('--config', $cfg) }
    $out = @(python @chk $AthenaKernelSource $AthenaBoot)
    $out | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw "$AthenaKernelSource is not the source of $AthenaBoot (check-source.py)" }
    $kver = ($out | Where-Object { $_ -match '^kver (\d+\.\d+\.\d+)$' } | Select-Object -Last 1) -replace '^kver ', ''
    if (-not $kver) { throw "check-source.py named no kernel version" }
    $athenaSourceName = "linux-$kver-techo5-athena-$Version-source.tar.xz"
}
# The store image a new unit gets must hold this release: the slot in it carries this -AthenaBoot
# (its kernel's sum file, as deploy-rootfs.sh writes it) and says this version (etc/techo5-release,
# "techo5 rootfs <version> built ..."). The image is an ext4 filesystem, gzipped, and both are small
# files whose bytes sit whole in its blocks, so the image is read as a stream and searched.
if ($AthenaImage) {
    $bootSum = (Get-FileHash -Algorithm SHA256 $AthenaBoot).Hash.ToLower()
    $holds = "import gzip,sys`nwant={w.encode():False for w in sys.argv[2:]}`nf=gzip.open(sys.argv[1],'rb'); tail=b''`nwhile not all(want.values()):`n    b=f.read(1<<20)`n    if not b: break`n    for w in want:`n        if w in tail+b: want[w]=True`n    tail=(tail+b)[-256:]`nmissing=[w.decode() for w,ok in want.items() if not ok]`nfor m in missing: print('missing: '+m)`nsys.exit(1 if missing else 0)"
    python -c $holds $AthenaImage "$bootSum  boot-athena.img`n" "techo5 rootfs $Version built "
    if ($LASTEXITCODE -ne 0) { throw "$AthenaImage does not hold this release: build it (mkstore.sh) from the athena rootfs made for $Version with KERNEL_IMAGE=$AthenaBoot" }
}
# What a published image must never carry (tools/check-image.py): an SSH key, this computer's user and
# name, this checkout's path, or a wake word model that is not one of the public ones tools/fetch-inputs.py
# fetches. The Skylight's also must not carry the unit's own Wi-Fi and Bluetooth firmware, which is the
# vendor's: each unit's store gets its own from its vendor partition at install.
$scanDeny = @($env:USERNAME, $env:COMPUTERNAME, (Resolve-Path (Join-Path $PSScriptRoot '..')).Path) | Where-Object { $_ }
$publicModels = (Select-String -Path (Join-Path $PSScriptRoot 'fetch-inputs.py') -Pattern "'([a-z0-9_]+\.tflite)':" -AllMatches |
    ForEach-Object { $_.Matches } | ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique) -join ','
if (-not $publicModels) { throw "no public wake word models found in tools/fetch-inputs.py" }
$unitFirmware = @('brcmfmac43456-sdio.bin', 'brcmfmac43456-sdio.txt', 'BCM4345C5.hcd', 'fw_bcm43456c5_ag.bin', 'nvram_ap6256.txt')
function Test-Image([string]$Path, [string[]]$NoFile = @(), [switch]$EmptyKeys) {
    $a = @((Join-Path $PSScriptRoot 'check-image.py'), '--models', $publicModels)
    foreach ($d in $scanDeny) { $a += @('--deny', $d) }
    foreach ($n in $NoFile) { $a += @('--no-file', $n) }
    if ($EmptyKeys) { $a += '--empty-keys' }
    python -I @a $Path | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw "$Path carries what no published image may (check-image.py)" }
}
if ($AthenaImage) { Test-Image $AthenaImage }
# The Shows' rootfs is published too, and athena's.
if ($Rootfs) { Test-Image $Rootfs }
if ($AthenaRootfs) { Test-Image $AthenaRootfs }
foreach ($b6 in $show618) { Test-Image $b6.Rootfs -NoFile @($b6.Fpga) }
# Every Show rootfs carries the echo canceller and Spotify Connect: deploy-rootfs.sh copies them only when
# bin/ has them, so a worktree without the prebuilts copied in would ship without either. And Tailscale,
# which deploy-rootfs.sh requires, checked here too with its license; and AirPlay 2 (its receiver and nqptp).
foreach ($t in @($Rootfs, $AthenaRootfs, $SkylightRootfs, $ThinkSmartRootfs, $Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs) | Where-Object { $_ }) {
    $names = @(& tar -tzf $t) -replace '^\./', ''
    foreach ($b in 'techo5-aec', 'techo5-librespot', 'techo5-shairport-sync', 'techo5-nqptp') {
        if ($names -notcontains "usr/local/bin/$b") { throw "$t has no usr/local/bin/${b}: copy bin/$b-arm into bin/ before building" }
    }
    if ($names -notcontains 'usr/local/bin/tailscaled' -or $names -notcontains 'usr/share/licenses/tailscale/LICENSE') {
        throw "$t has no Tailscale, or not its license: build bin/tailscaled-arm64 with tools/linux/build-tailscaled.sh"
    }
}
# A device gets a newer tailscaled only with a release, so a release does not ship one that has fallen
# behind (tools/check-tailscale-pin.py): the version tools/linux/build-tailscaled.sh pins against
# Tailscale's latest release and its security bulletins, and with -Binary, that an image's tailscaled is
# a build of the pinned version. -AllowStaleTailscale ships anyway.
function Test-TailscalePin([string[]]$Binary = @()) {
    $a = @((Join-Path $PSScriptRoot 'check-tailscale-pin.py'))
    if ($AllowStaleTailscale) { $a += '--allow-stale' }
    if ($Binary) { $a += '--stamp-only' }
    foreach ($f in $Binary) { $a += @('--binary', $f) }
    python -I @a | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw 'the Tailscale in this release is behind, or could not be checked (check-tailscale-pin.py): bump tools/linux/build-tailscaled.sh and rebuild, or pass -AllowStaleTailscale' }
}
if (@($Rootfs, $AthenaRootfs, $SkylightRootfs, $ThinkSmartRootfs, $Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs) | Where-Object { $_ }) { Test-TailscalePin }
# And the same build of each of these in every image, as with ffmpeg64.
foreach ($b in 'tailscaled', 'techo5-shairport-sync', 'techo5-nqptp') {
    $sums = @(foreach ($t in @($Rootfs, $AthenaRootfs, $SkylightRootfs, $ThinkSmartRootfs, $Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs) | Where-Object { $_ }) {
        $d = Join-Path ([System.IO.Path]::GetTempPath()) ("techo5-bin-" + [guid]::NewGuid())
        New-Item -ItemType Directory $d | Out-Null
        try {
            & tar -xzf $t -C $d ./usr/local/bin/$b
            if ($LASTEXITCODE -ne 0) { throw "${t}: usr/local/bin/$b could not be read" }
            if ($b -eq 'tailscaled') { Test-TailscalePin -Binary (Join-Path $d "usr/local/bin/$b") }
            (Get-FileHash -Algorithm SHA256 (Join-Path $d "usr/local/bin/$b")).Hash.ToLower()
        } finally { Remove-Item -Recurse -Force $d }
    })
    if (@($sums | Select-Object -Unique).Count -gt 1) { throw "the images carry different builds of $b ($($sums -join ', ')): build them all from one bin/" }
    if ($sums) { Write-Host "== ${b}: sha256 $($sums[0])" }
}

# The Skylight: its three images and the kernel's source from one release, with its rootfs. install-skylight.py
# takes the installer, boot and store images from one release, and a kernel is published only with its
# source (the GPL).
$skylightSet = @($SkylightStore, $SkylightBoot, $SkylightInstaller, $SkylightKernelSource)
$skylightGiven = @($skylightSet | Where-Object { $_ }).Count
if ($skylightGiven -and $skylightGiven -ne $skylightSet.Count) {
    throw "SkylightStore, SkylightBoot, SkylightInstaller and SkylightKernelSource go together: install-skylight.py needs the three images from one release, and the GPL the kernel's source"
}
if ($skylightGiven -and -not $SkylightRootfs) { throw "the Skylight's images need -SkylightRootfs: the store holds it, and installed units update from it" }
if (-not $skylightGiven -and -not $NoSkylight -and -not $Prerelease -and $Version -notmatch '-') {
    throw "no Skylight images: install-skylight.py takes the latest release's, and would find none (pass -NoSkylight to release without them)"
}
if ($SkylightRootfs) {
    $board = (& tar -xzOf $SkylightRootfs ./etc/techo5/device.conf) -match '^T5_BOARD=' | Select-Object -Last 1
    if ($board -ne 'T5_BOARD=skylight') { throw "$SkylightRootfs is not a Skylight rootfs (device.conf: '$board'); build it with DEVICE_OVERLAY=tools/linux/skylight/overlay" }
    # It carries the kernel it was tested with, which goes to recovery once the slot is good
    # (echod/internal/update/kernel): this release's boot image, as for athena.
    $kernelSum = & tar -xzOf $SkylightRootfs ./usr/share/techo5/kernel/boot-skylight.img.sha256 2>$null
    if ($SkylightBoot) {
        if (-not $kernelSum) { throw "$SkylightRootfs carries no kernel: build it with KERNEL_IMAGE=$SkylightBoot (deploy-rootfs.sh), or updates never bring units this kernel" }
        $want = (Get-FileHash -Algorithm SHA256 $SkylightBoot).Hash.ToLower()
        $got = (("$kernelSum".Trim()) -split '\s+')[0].ToLower()
        if ($got -ne $want) { throw "$SkylightRootfs carries kernel $got, but -SkylightBoot is ${want}: build the rootfs with KERNEL_IMAGE=$SkylightBoot" }
    } elseif ($kernelSum) {
        throw "$SkylightRootfs carries a kernel but this release publishes no -SkylightBoot: give the boot image it was built with (and its source)"
    } else {
        Write-Warning "$SkylightRootfs carries no kernel: updates leave each unit's kernel as it is"
    }
    Test-Image $SkylightRootfs -NoFile $unitFirmware -EmptyKeys
}
$skylightSourceName = $null
if ($skylightGiven) {
    $kdir = Join-Path $PSScriptRoot 'linux/skylight/kernel'
    python -I (Join-Path $kdir 'check-boot.py') $SkylightBoot
    if ($LASTEXITCODE -ne 0) { throw "$SkylightBoot is not a Skylight boot image (check-boot.py)" }
    python -I (Join-Path $kdir 'check-boot.py') --installer --kernel-of $SkylightBoot $SkylightInstaller
    if ($LASTEXITCODE -ne 0) { throw "$SkylightInstaller is not the installer image of $SkylightBoot's kernel (check-boot.py --installer)" }
    # The source must be what built the kernel both images carry; build.sh's kernel.config beside the
    # boot image is compared too, when it is there.
    $chk = @((Join-Path $kdir 'check-source.py'))
    $cfg = Join-Path (Split-Path -Parent (Resolve-Path $SkylightBoot)) 'kernel.config'
    if (Test-Path -LiteralPath $cfg -PathType Leaf) { $chk += @('--config', $cfg) }
    $out = @(python -I @chk $SkylightKernelSource $SkylightBoot)
    $out | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw "$SkylightKernelSource is not the source of $SkylightBoot (check-source.py)" }
    $kver = ($out | Where-Object { $_ -match '^kver (\d+\.\d+\.\d+)$' } | Select-Object -Last 1) -replace '^kver ', ''
    if (-not $kver) { throw "check-source.py named no kernel version" }
    $skylightSourceName = "linux-$kver-techo5-skylight-$Version-source.tar.xz"
    # The store a new unit gets: ext4 labeled techo5-store (install-skylight.py checks it too), holding
    # this release's rootfs and kernel, and nothing a published image must not carry.
    python -I -c "import gzip,sys; b=gzip.open(sys.argv[1],'rb').read(2048); sys.exit(0 if b[1080:1082]==b'\x53\xef' and b[1144:1160].rstrip(b'\0')==b'techo5-store' else 1)" $SkylightStore
    if ($LASTEXITCODE -ne 0) { throw "$SkylightStore is not a gzipped ext4 labeled techo5-store (mkstore.sh)" }
    $bootSum = (Get-FileHash -Algorithm SHA256 $SkylightBoot).Hash.ToLower()
    $holds = "import gzip,sys`nwant={w.encode():False for w in sys.argv[2:]}`nf=gzip.open(sys.argv[1],'rb'); tail=b''`nwhile not all(want.values()):`n    b=f.read(1<<20)`n    if not b: break`n    for w in want:`n        if w in tail+b: want[w]=True`n    tail=(tail+b)[-256:]`nmissing=[w.decode() for w,ok in want.items() if not ok]`nfor m in missing: print('missing: '+m)`nsys.exit(1 if missing else 0)"
    python -I -c $holds $SkylightStore "$bootSum  boot-skylight.img`n" "techo5 rootfs $Version built "
    if ($LASTEXITCODE -ne 0) { throw "$SkylightStore does not hold this release: build it (mkstore.sh -k none) from the Skylight rootfs made for $Version with KERNEL_IMAGE=$SkylightBoot" }
    Test-Image $SkylightStore -NoFile $unitFirmware
}
# The ThinkSmart View: its rootfs, the kernel it carries and that kernel's source go together. Every
# slot starts with its own kernel (tools/linux/thinksmart/lk2nd-ab), so a rootfs without one is refused.
$thinkSmartSourceName = $null
$thinkSmartLk2ndSourceName = $null
$thinkSmartSet = @($ThinkSmartRootfs, $ThinkSmartBoot, $ThinkSmartKernelSource)
$thinkSmartGiven = @($thinkSmartSet | Where-Object { $_ }).Count
if ($thinkSmartGiven -and $thinkSmartGiven -ne $thinkSmartSet.Count) {
    throw "ThinkSmartRootfs, ThinkSmartBoot and ThinkSmartKernelSource go together: each slot starts with the kernel its rootfs carries, and the GPL wants that kernel's source"
}
if ($ThinkSmartRootfs) {
    $board = (& tar -xzOf $ThinkSmartRootfs ./etc/techo5/device.conf) -match '^T5_BOARD=' | Select-Object -Last 1
    if ($board -ne 'T5_BOARD=thinksmart') { throw "$ThinkSmartRootfs is not a ThinkSmart View rootfs (device.conf: '$board'); build it with DEVICE_OVERLAY=tools/linux/thinksmart/overlay" }
    $kdir = Join-Path $PSScriptRoot 'linux/thinksmart/kernel'
    python -I (Join-Path $kdir 'pack.py') check $ThinkSmartBoot
    if ($LASTEXITCODE -ne 0) { throw "$ThinkSmartBoot is not a ThinkSmart View boot image lk2nd can start (pack.py check)" }
    $kernelSum = & tar -xzOf $ThinkSmartRootfs ./usr/share/techo5/kernel/boot-thinksmart.img.sha256 2>$null
    if (-not $kernelSum) { throw "$ThinkSmartRootfs carries no kernel: build it with KERNEL_IMAGE=$ThinkSmartBoot (deploy-rootfs.sh)" }
    $want = (Get-FileHash -Algorithm SHA256 $ThinkSmartBoot).Hash.ToLower()
    $got = ($kernelSum -split '\s+')[0].ToLower()
    if ($got -ne $want) { throw "$ThinkSmartRootfs carries kernel $got, but -ThinkSmartBoot is ${want}: build the rootfs with KERNEL_IMAGE=$ThinkSmartBoot" }
    # The source must be what built the kernel: check-source.py ties it to the boot image's own
    # configuration, and to build.sh's kernel.config beside the image when it is there.
    $chk = @((Join-Path $kdir 'check-source.py'))
    $cfg = Join-Path (Split-Path -Parent (Resolve-Path $ThinkSmartBoot)) 'kernel.config'
    if (Test-Path -LiteralPath $cfg -PathType Leaf) { $chk += @('--config', $cfg) }
    $out = @(python -I @chk $ThinkSmartKernelSource $ThinkSmartBoot)
    $out | ForEach-Object { Write-Host $_ }
    if ($LASTEXITCODE -ne 0) { throw "$ThinkSmartKernelSource is not the source of $ThinkSmartBoot (check-source.py)" }
    $kver = ($out | Where-Object { $_ -match '^kver (\d+\.\d+\.\d+)$' } | Select-Object -Last 1) -replace '^kver ', ''
    if (-not $kver) { throw "check-source.py named no kernel version" }
    $thinkSmartSourceName = "linux-$kver-techo5-thinksmart-$Version-source.tar.xz"
    Test-Image $ThinkSmartRootfs -EmptyKeys
}
if ($ThinkSmartSystem -and -not $ThinkSmartRootfs) { throw "-ThinkSmartSystem needs -ThinkSmartRootfs: the image holds that rootfs, and installed units update from it" }
if ($ThinkSmartSystem) {
    # mkimage.sh's: 4694016 sectors, the MBR's two partitions (lk2nd's boot files at 2048, the store at
    # 499712, ext4 labeled techo5-store), as install-thinksmart.py checks it; this release's rootfs and
    # kernel in its store; none of the unit's firmware, and no SSH key.
    python -I -c "import gzip,struct,sys`nf=gzip.open(sys.argv[1],'rb'); m=f.read(512)`nparts=[struct.unpack_from('<4xB3xII',m,446+16*i)[1:] for i in range(2)]`nf.seek(499712*512+1024); sb=f.read(1024)`nok=m[510:]==b'\x55\xaa' and parts==[(2048,497664),(499712,4194304)] and sb[56:58]==b'\x53\xef' and sb[120:136].rstrip(b'\0')==b'techo5-store'`nn=499712*512+2048`nwhile True:`n    b=f.read(1<<24)`n    if not b: break`n    n+=len(b)`nsys.exit(0 if ok and n==4694016*512 else 1)" $ThinkSmartSystem
    if ($LASTEXITCODE -ne 0) { throw "$ThinkSmartSystem is not a gzipped ThinkSmart View system image (mkimage.sh)" }
    $bootSum = (Get-FileHash -Algorithm SHA256 $ThinkSmartBoot).Hash.ToLower()
    $holds = "import gzip,sys`nwant={w.encode():False for w in sys.argv[2:]}`nf=gzip.open(sys.argv[1],'rb'); tail=b''`nwhile not all(want.values()):`n    b=f.read(1<<20)`n    if not b: break`n    for w in want:`n        if w in tail+b: want[w]=True`n    tail=(tail+b)[-256:]`nmissing=[w.decode() for w,ok in want.items() if not ok]`nfor m in missing: print('missing: '+m)`nsys.exit(1 if missing else 0)"
    python -I -c $holds $ThinkSmartSystem "$bootSum  boot-thinksmart.img`n" "techo5 rootfs $Version built "
    if ($LASTEXITCODE -ne 0) { throw "$ThinkSmartSystem does not hold this release: build it (mkstore.sh -k none, mkimage.sh) from the ThinkSmart rootfs made for $Version" }
    Test-Image $ThinkSmartSystem -NoFile @('firmware-sdio-6.bin', 'board-2.bin', 'rampatch_00150100.bin', 'nvm_00150100.bin', 'a506_zap.mdt', 'tas5728m_dsp_lenovo_cd-18781y.bin')
    if (-not $ThinkSmartLk2nd) { throw "-ThinkSmartSystem needs -ThinkSmartLk2nd: install-thinksmart.py writes the release's lk2nd into boot" }
}
if ($ThinkSmartLk2nd -and -not $ThinkSmartSystem) { throw "-ThinkSmartLk2nd goes with -ThinkSmartSystem" }
if ($ThinkSmartLk2nd) {
    # The checks install-thinksmart.py makes (check_lk2nd): an lk2nd boot image for this board, no QCDT
    # appended, an AVB1 signature right after the image.
    python -I -c "import struct,sys`nd=open(sys.argv[1],'rb').read()`nk,_,r,_,s,_,_,pg,dt=struct.unpack_from('<9I',d,8)`np=lambda n:-(-n//pg)*pg`ne=pg+p(k)+p(r)+p(s)+p(dt) if pg in (2048,4096) else len(d)+1`nok=d[:8]==b'ANDROID!' and b'lk2nd' in d and b'lenovo,cd-18781y' in d and dt==0 and d[e:e+2]==b'\x30\x82'`nsys.exit(0 if ok else 1)" $ThinkSmartLk2nd
    if ($LASTEXITCODE -ne 0) { throw "$ThinkSmartLk2nd is not an lk2nd this board's bootloader starts (signed, no QCDT, lenovo,cd-18781y): build it with tools/linux/thinksmart/lk2nd/build.sh" }
    if (-not $ThinkSmartLk2ndSource) { throw "-ThinkSmartLk2nd needs -ThinkSmartLk2ndSource: the image carries GPL-2.0 parts, and the GPL wants their source" }
    $lk2ndTag = python -I -c "import re,sys,tarfile`nt=tarfile.open(sys.argv[1]); top={n.split('/')[0] for n in t.getnames()}`nm=re.fullmatch(r'lk2nd-([0-9.]+)', top.pop()) if len(top)==1 else None`nif not m or m.group(0)+'/lk2nd/device/dts/msm8953/apq8053-lenovo-cd-18781y.dts' not in t.getnames(): sys.exit(1)`nprint(m.group(1))" $ThinkSmartLk2ndSource
    if ($LASTEXITCODE -ne 0 -or -not $lk2ndTag) { throw "$ThinkSmartLk2ndSource is not lk2nd/build.sh's source tarball" }
    $thinkSmartLk2ndSourceName = "lk2nd-$lk2ndTag-techo5-thinksmart-$Version-source.tar.gz"
}
if ($ThinkSmartLk2ndSource -and -not $ThinkSmartLk2nd) { throw "-ThinkSmartLk2ndSource goes with -ThinkSmartLk2nd" }
if (-not $SignKey -or -not (Test-Path $SignKey)) { throw "no release signing key: set TECHO5_SIGN_KEY or pass -SignKey" }
$repo = 'HuskerMinion/techo5'
# What techo5-lenovo's release publishes, taken from the release itself: it has to be out, not a draft, and hold
# every file its manifest names at the size named, or Views would be offered an update they cannot fetch.
# mkmanifest checks its signature and version (-include).
$lenovoManifest = ''
if ($Lenovo) {
    if (@($thinkSmartSet + @($ThinkSmartSystem, $ThinkSmartLk2nd, $ThinkSmartLk2ndSource) | Where-Object { $_ })) { throw "-Lenovo takes the ThinkSmart View's files from techo5-lenovo's release: give no -ThinkSmart files with it" }
    $lenovoRepo = 'HuskerMinion/techo5-lenovo'
    $lenovoDir = Join-Path ([System.IO.Path]::GetTempPath()) "techo5-lenovo-$PID"
    New-Item -ItemType Directory -Force $lenovoDir | Out-Null
    & gh release download $Version --repo $lenovoRepo -p manifest.json -p manifest.json.sig -D $lenovoDir --clobber
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path (Join-Path $lenovoDir 'manifest.json.sig'))) { throw "$lenovoRepo has no release $Version with a signed manifest: publish it first, or leave -Lenovo out" }
    $lenovoManifest = Join-Path $lenovoDir 'manifest.json'
    $lenovoRelease = (& gh release view $Version --repo $lenovoRepo --json isDraft,assets) -join "`n" | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $lenovoRelease.isDraft) { throw "$lenovoRepo's release $Version is not published" }
    $m = Get-Content -Raw $lenovoManifest | ConvertFrom-Json
    foreach ($e in @($m.rootfs.PSObject.Properties) + @($m.assets.PSObject.Properties) | Where-Object { $_ }) {
        $n = Split-Path -Leaf $e.Value.url
        if ($e.Value.url -ne "https://github.com/$lenovoRepo/releases/download/$Version/$n") { throw "$lenovoRepo's manifest names $n at $($e.Value.url), which is not its release $Version" }
        $there = $lenovoRelease.assets | Where-Object { $_.name -eq $n }
        if (-not $there -or $there.size -ne $e.Value.size -or ($there.digest -and $there.digest -ne "sha256:$($e.Value.sha256)")) { throw "$lenovoRepo's release $Version does not hold $n as its manifest names it" }
    }
    Write-Host "== ThinkSmart View: from $lenovoRepo $Version"
} elseif (-not $ThinkSmartRootfs) {
    Write-Warning "no -Lenovo and no -ThinkSmartRootfs: ThinkSmart Views are not offered this release"
}
$root = Resolve-Path (Join-Path $PSScriptRoot '..')
# The add-on catalog is signed and published at the end, once the release is up (below). Its checks run
# here first as a dry run, so a techo5-addons checkout that is missing or not at its origin/main, or a
# catalog mkcatalog refuses, stops the release before anything is published rather than after.
& (Join-Path $PSScriptRoot 'sign-catalog.ps1') -SignKey $SignKey -Go $Go -Repo $repo -Catalog $AddonCatalog -FirstFormat2:$FirstFormat2Catalog -WhatIf
$bin = Join-Path $root 'bin'
New-Item -ItemType Directory -Force $bin | Out-Null

Push-Location (Join-Path $root 'echod')
try {
    $commit = (git rev-parse --short HEAD).Trim()

    if ($PrebuiltArm) {
        Write-Host "== using prebuilt binaries (CI, tag $Version)"
        foreach ($f in @($PrebuiltArm, $PrebuiltArmDot)) {
            if (-not (Test-Path -LiteralPath $f -PathType Leaf)) { throw "prebuilt binary not found: $f" }
            & gh attestation verify $f --repo $repo --source-ref "refs/tags/$Version" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "$f is not attested as built by CI from tag $Version" }
        }
        Copy-Item $PrebuiltArm (Join-Path $bin 'echod-arm') -Force
        Copy-Item $PrebuiltArmDot (Join-Path $bin 'echod-arm-dot') -Force
    } else {
        $date = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
        $pkg = 'github.com/HuskerMinion/techo5/echod/internal/layout'
        $ldflags = "-s -w -X '$pkg.Version=$Version' -X '$pkg.GitCommit=$commit' -X '$pkg.BuildDate=$date'"

        Write-Host "== building echod-arm $Version ($commit)"
        $env:GOOS = 'linux'; $env:GOARCH = 'arm'; $env:GOARM = '7'; $env:CGO_ENABLED = '0'
        & $Go build -trimpath -ldflags $ldflags -o (Join-Path $bin 'echod-arm') ./cmd/echod
        if ($LASTEXITCODE -ne 0) { throw 'build failed' }
        Write-Host "== building echod-arm-dot $Version ($commit)"
        & $Go build -tags dot -trimpath -ldflags $ldflags -o (Join-Path $bin 'echod-arm-dot') ./cmd/echod
        if ($LASTEXITCODE -ne 0) { throw 'dot build failed' }
        $env:GOOS = $null; $env:GOARCH = $null; $env:GOARM = $null; $env:CGO_ENABLED = $null
    }

    $agentAssets = @()
    if ($Agents) {
        foreach ($n in @('techo5-deck-windows-amd64.exe', 'techo5-deck-windows-arm64.exe', 'techo5-deck-macos-amd64', 'techo5-deck-macos-arm64', 'techo5-deck-linux-amd64', 'techo5-deck-linux-arm64')) {
            $f = Join-Path $Agents $n
            if (-not (Test-Path -LiteralPath $f -PathType Leaf)) { throw "deck agent not found: $f" }
            & gh attestation verify $f --repo $repo --source-ref "refs/tags/$Version" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "$f is not attested as built by CI from tag $Version" }
            $named = Join-Path $bin $n
            Copy-Item $f $named -Force
            $agentAssets += $named
        }
    }

    # The boot images are named in the manifest, so they have to be under their published names before
    # it is written. An image built without --no-key carries the builder's key in its initramfs; that
    # must not ship. The check is for the file entry (its name ends in a NUL), not the init script that
    # mentions it.
    $noKey = "import gzip,lzma,struct,sys; b=open(sys.argv[1],'rb').read(); ks,_,rs=struct.unpack('<3I',b[8:20]); ps=struct.unpack('<I',b[36:40])[0]; r0=ps+((ks+ps-1)//ps)*ps; r=b[r0:r0+rs]; d=gzip.decompress(r) if r[:2]==b'\x1f\x8b' else lzma.decompress(r); sys.exit(1 if b'root/.ssh/authorized_keys'+bytes(1) in d else 0)"
    $pinned49 = "import hashlib,re,struct,sys; b=open(sys.argv[1],'rb').read(); ks,_,rs,_,ss=struct.unpack('<5I',b[8:28]); ps=struct.unpack('<I',b[36:40])[0]; r=lambda n:(n+ps-1)//ps*ps; h=hashlib.sha256(b[:ps+r(ks)+r(rs)+r(ss)]).hexdigest(); g=open(sys.argv[2]).read(); m=g[g.index('var pinnedCronos49'):]; m=m[:m.index('}')]; q=chr(34); t=[l.split()[0] for l in open(sys.argv[3]) if l.strip() and not l.startswith('#')]; sys.exit(0 if q+h+q in m and h in t else 1)"
    $bootAssets = @()
    foreach ($img in @(@{ Path = $Boot; Name = "techo5-boot-$Version.img" },
                       @{ Path = $CheckersBoot; Name = "techo5-boot-checkers-$Version.img" },
                       @{ Path = $CrownBoot; Name = "techo5-boot-crown-$Version.img" })) {
        if (-not $img.Path) { continue }
        python -c $noKey $img.Path
        if ($LASTEXITCODE -ne 0) { throw "$($img.Path) carries an SSH key: build it with build-image.sh --no-key" }
        # The 2nd gen Show 5's 4.9 boot image must be one the daemon's kernel package and the 6.18 installer
        # know (pinnedCronos49, echod/internal/update/kernel/image.go, hashed at the image's own extent): a
        # unit installed from this release can otherwise never go to 6.18 or come back to 4.9 from it.
        if ($img.Name -eq "techo5-boot-$Version.img") {
            python -I -c $pinned49 $img.Path (Join-Path $PSScriptRoot '../echod/internal/update/kernel/image.go') (Join-Path $PSScriptRoot 'cronos49-pins.txt')
            if ($LASTEXITCODE -ne 0) { throw "$($img.Path) is a 4.9 boot image the kernel package or the 6.18 installer does not pin: add its sha256 (at its own extent) to pinnedCronos49 in echod/internal/update/kernel/image.go and to tools/cronos49-pins.txt (tools/cronos49-pins.py)" }
        }
        $named = Join-Path $bin $img.Name
        Copy-Item $img.Path $named -Force
        $bootAssets += $named
    }
    # install-show.py looks a release's boot image up in that release's own signed manifest, and walks
    # back through older releases when it is not there. That walk is bounded (GitHub lists releases a
    # page at a time), so every release carries the Show boot images itself: one this release does not
    # build is copied forward from the newest earlier release whose signed manifest names it, after its
    # SHA-256 is checked against that manifest.
    $carried = @($bootAssets | ForEach-Object { Split-Path -Leaf $_ })
    $earlier = $null
    foreach ($n in @("techo5-boot-$Version.img", "techo5-boot-checkers-$Version.img", "techo5-boot-crown-$Version.img")) {
        if ($carried -contains $n) { continue }
        if ($null -eq $earlier) {
            $earlier = @(& gh api "repos/$repo/releases?per_page=100" --paginate -q '.[].tag_name' | Where-Object { $_ -ne $Version -and $_ -match '^v\d+\.\d+\.\d+$' })
            if ($LASTEXITCODE -ne 0) { throw 'could not list the earlier releases to copy boot images from' }
        }
        $generic = $n.Replace($Version, '*')
        $found = $false
        foreach ($tag in $earlier) {
            $old = $generic.Replace('*', $tag)
            $m = (& gh release download $tag --repo $repo -p manifest.json -O - 2>$null) -join "`n"
            if ($LASTEXITCODE -ne 0 -or -not $m) { continue }
            $entry = ($m | ConvertFrom-Json).assets.$old
            if (-not $entry) { continue }
            $dir = Join-Path $bin "carry-$tag"
            New-Item -ItemType Directory -Force $dir | Out-Null
            & gh release download $tag --repo $repo -p $old -D $dir --clobber
            if ($LASTEXITCODE -ne 0) { throw "could not download $old from $tag" }
            $got = (Get-FileHash -Algorithm SHA256 (Join-Path $dir $old)).Hash.ToLower()
            if ($got -ne $entry.sha256) { throw "$old from $tag is not the one its signed manifest names ($got, not $($entry.sha256))" }
            $named = Join-Path $bin $n
            Copy-Item (Join-Path $dir $old) $named -Force
            $bootAssets += $named
            Write-Host "== $n`: copied forward from $tag (sha256 $got)"
            $found = $true
            break
        }
        if (-not $found) { throw "no earlier release names $generic in its signed manifest, and this release builds none: give it with -Boot, -CheckersBoot or -CrownBoot" }
    }
    # athena's store image: what install-athena.py writes to a new unit's system partition. The rescue
    # environment on it takes SSH keys from the image (root/.ssh/authorized_keys), so a published one
    # must carry none; a key line in the image is an "ssh-<type> AAAA" string anywhere in its blocks.
    if ($AthenaImage) {
        $hasKey = "import gzip,re,sys; f=gzip.open(sys.argv[1],'rb'); tail=b''`nwhile True:`n    b=f.read(1<<20)`n    if not b: break`n    if re.search(rb'(ssh-(ed25519|rsa|dss)|ecdsa-sha2-nistp\d+) AAAA', tail+b): sys.exit(1)`n    tail=b[-64:]"
        python -c $hasKey $AthenaImage
        if ($LASTEXITCODE -ne 0) { throw "$AthenaImage carries an SSH key: build it with mkstore.sh -k none" }
        $named = Join-Path $bin "techo5-system-athena-$Version.img.gz"
        Copy-Item $AthenaImage $named -Force
        $bootAssets += $named
    }
    foreach ($b6 in $show618) {
        $dev6, $boot6 = $b6.Dev, $b6.Boot
        # The release image of a Show on 6.18: the release init (--system), against the hardening baseline of
        # the compiler it was built with.
        $kdir = Join-Path $PSScriptRoot 'linux/mt8163/kernel'
        foreach ($bl in "hardening-baseline-$dev6-llvm.json", "hardening-baseline-$dev6.json") {
            python (Join-Path $kdir 'check-boot.py') --board $dev6 --system --baseline (Join-Path $kdir $bl) $boot6
            if ($LASTEXITCODE -eq 0) { break }
        }
        if ($LASTEXITCODE -ne 0) { throw "$boot6 is not a released $dev6 6.18 boot image (check-boot.py --board $dev6 --system)" }
        $named = Join-Path $bin "techo5-boot-${dev6}618-$Version.img"
        Copy-Item $boot6 $named -Force
        $bootAssets += $named
    }
    if ($AthenaBoot) {
        python (Join-Path $PSScriptRoot 'linux/athena/kernel/check-boot.py') $AthenaBoot
        if ($LASTEXITCODE -ne 0) { throw "$AthenaBoot is not a clean athena boot image (check-boot.py): its tuning slot must be empty" }
        $named = Join-Path $bin "techo5-boot-athena-$Version.img"
        Copy-Item $AthenaBoot $named -Force
        $bootAssets += $named
    }
    # athena's U-Boot, as CI built and attested it for this tag: an arm64 Image carrying TECHO5's marker
    # (CONFIG_AB_SELF_MARKER, by which echod and install-athena.py never write a kernel over it).
    $ubootSourceNamed = $null
    if ($AthenaUBoot) {
        foreach ($f in @($AthenaUBoot, $AthenaUBootSource)) {
            if (-not (Test-Path -LiteralPath $f -PathType Leaf)) { throw "not found: $f" }
            & gh attestation verify $f --repo $repo --source-ref "refs/tags/$Version" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "$f is not attested as built by CI from tag $Version" }
        }
        $isUBoot = "import sys; b=open(sys.argv[1],'rb').read(); sys.exit(0 if b[56:60]==b'ARM\x64' and b'techo5-athena-uboot-image' in b else 1)"
        python -I -c $isUBoot $AthenaUBoot
        if ($LASTEXITCODE -ne 0) { throw "$AthenaUBoot is not TECHO5's athena U-Boot (no arm64 Image header, or no marker)" }
        $named = Join-Path $bin "techo5-uboot-athena-$Version.bin"
        Copy-Item $AthenaUBoot $named -Force
        $bootAssets += $named
        $ubootSourceNamed = Join-Path $bin "techo5-uboot-athena-$Version-source.tar.gz"
        Copy-Item $AthenaUBootSource $ubootSourceNamed -Force
        $ubootSum = (Get-FileHash -Algorithm SHA256 $named).Hash.ToLower()
        Write-Host "== techo5-uboot-athena-$Version.bin: sha256 $ubootSum"
    } else {
        Write-Warning "no -AthenaUBoot: install-athena.py --boot-layer cannot install the boot layer from this release"
    }
    # The Skylight's: the store image, the boot image and the installer image, each named in the signed
    # manifest for install-skylight.py.
    foreach ($img in @(@{ Path = $SkylightStore; Name = "techo5-store-skylight-$Version.img.gz" },
                       @{ Path = $SkylightBoot; Name = "techo5-boot-skylight-$Version.img" },
                       @{ Path = $SkylightInstaller; Name = "techo5-installer-skylight-$Version.img" })) {
        if (-not $img.Path) { continue }
        $named = Join-Path $bin $img.Name
        Copy-Item $img.Path $named -Force
        $bootAssets += $named
    }
    $skylightRootfsNamed = $null
    if ($SkylightRootfs) {
        $skylightRootfsNamed = Join-Path $bin "techo5-rootfs-skylight-$Version.tar.gz"
        Copy-Item $SkylightRootfs $skylightRootfsNamed -Force
    }
    $thinkSmartRootfsNamed = $null
    if ($ThinkSmartRootfs) {
        $thinkSmartRootfsNamed = Join-Path $bin "techo5-rootfs-thinksmart-$Version.tar.gz"
        Copy-Item $ThinkSmartRootfs $thinkSmartRootfsNamed -Force
        $named = Join-Path $bin "techo5-boot-thinksmart-$Version.img"
        Copy-Item $ThinkSmartBoot $named -Force
        $bootAssets += $named
        if ($ThinkSmartSystem) {
            $named = Join-Path $bin "techo5-system-thinksmart-$Version.img.gz"
            Copy-Item $ThinkSmartSystem $named -Force
            $bootAssets += $named
            $named = Join-Path $bin "techo5-lk2nd-thinksmart-$Version.img"
            Copy-Item $ThinkSmartLk2nd $named -Force
            $bootAssets += $named
        } else {
            Write-Warning "no -ThinkSmartSystem: install-thinksmart.py has nothing to install from this release"
        }
    }
    $athenaRootfsNamed = $null
    if ($AthenaRootfs) {
        $athenaRootfsNamed = Join-Path $bin "techo5-rootfs-athena-$Version.tar.gz"
        Copy-Item $AthenaRootfs $athenaRootfsNamed -Force
    }

    foreach ($b6 in $show618) {
        $b6.RootfsNamed = Join-Path $bin "techo5-rootfs-$($b6.Dev)618-$Version.tar.gz"
        Copy-Item $b6.Rootfs $b6.RootfsNamed -Force
    }

    # Files no image carries, which a device downloads from the release its daemon pins them to, by size
    # and SHA-256: the Japanese and emoji fonts (feature/cjkfont) and the person detection model
    # (feature/person, pinned.go).
    # The release a pin names publishes the file, the same bytes; a later one checks it is still there.
    foreach ($p in @(@{ Pin = 'feature/cjkfont/cjkfont.go'; Asset = 'techo5-noto-sans-jp.tar.gz'; Build = 'tools/fonts/make_cjk_font.py' },
                     @{ Pin = 'feature/cjkfont/emoji.go'; Asset = 'techo5-noto-emoji.tar.gz'; Build = 'tools/fonts/make_emoji_font.py' },
                     @{ Pin = 'feature/cjkfont/coloremoji.go'; Asset = 'techo5-fluent-emoji.tar.gz'; Build = 'tools/fonts/make_color_emoji_font.py' },
                     @{ Pin = 'feature/person/pinned.go'; Asset = 'techo5-person-detect.tflite'; Build = 'a copy of echod/internal/feature/person/testdata/person_detect.tflite' })) {
        $pin = Get-Content -Raw (Join-Path $PSScriptRoot "../echod/internal/$($p.Pin)")
        if ($pin -notmatch ('releases/download/([^/"]+)/' + [regex]::Escape($p.Asset) + '"')) { throw "$($p.Pin) names no $($p.Asset)" }
        $pinTag = $Matches[1]
        $pinSha = [regex]::Match($pin, 'SHA256:\s*"([0-9a-f]{64})"').Groups[1].Value
        $pinSize = [regex]::Match($pin, 'Size:\s*(\d+)').Groups[1].Value
        if ($pinTag -eq $Version) {
            $file = Join-Path $bin $p.Asset
            if (-not (Test-Path $file)) { throw "no ${file}: build it with $($p.Build)" }
            $got = (Get-FileHash -Algorithm SHA256 $file).Hash.ToLower()
            if ($got -ne $pinSha -or (Get-Item $file).Length -ne [int64]$pinSize) {
                throw "$file is not the one $($p.Pin) names ($got, $((Get-Item $file).Length) bytes)"
            }
            Write-Host "== $($p.Asset): sha256 $got"
            $bootAssets += $file
        } else {
            # By the checksum GitHub keeps for the file, so a replaced upload is caught as well as a missing one.
            $there = @(& gh release view $pinTag --repo $repo --json assets -q (".assets[] | select(.name==`"" + $p.Asset + "`") | .digest + `" `" + (.size|tostring)"))
            if ($there.Count -eq 0) { throw "$($p.Pin)'s $($p.Asset) is not in release $pinTag" }
            if ($there[0] -ne "sha256:$pinSha $pinSize") {
                throw "$($p.Pin)'s $($p.Asset) in release $pinTag is not the file it pins ($($there[0]), want sha256:$pinSha $pinSize)"
            }
        }
    }

    # Every Show must have a boot image named in this manifest, or install-show.py (or the athena and
    # Skylight installers) fails for it on a release that was published without one.
    $have = @($bootAssets | ForEach-Object { Split-Path -Leaf $_ })
    foreach ($n in @("techo5-boot-$Version.img", "techo5-boot-checkers-$Version.img", "techo5-boot-crown-$Version.img",
                     "techo5-boot-athena-$Version.img", "techo5-boot-skylight-$Version.img")) {
        if ($have -notcontains $n) { throw "this release would be published without $n in its signed manifest: -AthenaBoot and -SkylightBoot are needed on every release" }
    }

    Write-Host "== manifest"
    $from = "https://github.com/$repo/releases/download/$Version"
    $mk = @('run', './cmd/mkmanifest', '-version', $Version, '-title', "TECHO5 $Version", '-notes', $Notes,
        '-release-url', "https://github.com/$repo/releases/tag/$Version",
        '-from', $from, '-arm', (Join-Path $bin 'echod-arm'), '-arm-dot', (Join-Path $bin 'echod-arm-dot'),
        '-out', (Join-Path $bin 'manifest.json'), '-sign-key', $SignKey)
    if ($Rootfs) { $mk += @('-rootfs-arm', $Rootfs) }
    if ($DotRootfs) { $mk += @('-rootfs-arm-dot', $DotRootfs) }
    if ($athenaRootfsNamed) { $mk += @('-rootfs-arm-athena', $athenaRootfsNamed) }
    foreach ($b6 in $show618) { $mk += @('-rootfs', "arm-$($b6.Dev)618=$($b6.RootfsNamed)") }
    if ($skylightRootfsNamed) { $mk += @('-rootfs-arm-skylight', $skylightRootfsNamed) }
    if ($thinkSmartRootfsNamed) { $mk += @('-rootfs', "arm-thinksmart=$thinkSmartRootfsNamed") }
    # Under the signature, not just in SHA256SUMS: install-show.py writes a boot image to a unit, and
    # nothing signs SHA256SUMS, so whatever could serve a substituted list could serve the image too.
    foreach ($a in $bootAssets + $agentAssets) { $mk += @('-asset', $a) }
    if ($lenovoManifest) { $mk += @('-include', $lenovoManifest) }
    & $Go @mk
    if ($LASTEXITCODE -ne 0) { throw 'mkmanifest failed' }
    Get-Content (Join-Path $bin 'manifest.json')
} finally { Pop-Location }

Write-Host "== release $Version"
$args = @('release', 'create', $Version, (Join-Path $bin 'echod-arm'), (Join-Path $bin 'echod-arm-dot'), (Join-Path $bin 'manifest.json'),
    (Join-Path $bin 'manifest.json.sig'), '--repo', $repo, '--title', $Version, '--notes', $Notes)
if ($Rootfs) { $args += $Rootfs }
if ($DotRootfs) { $args += $DotRootfs }
if ($athenaRootfsNamed) { $args += $athenaRootfsNamed }
foreach ($b6 in $show618) { $args += $b6.RootfsNamed }
if ($skylightRootfsNamed) { $args += $skylightRootfsNamed }
if ($thinkSmartRootfsNamed) { $args += $thinkSmartRootfsNamed }
$args += $bootAssets
$args += $agentAssets
$named = Join-Path $bin "techo5-third-party-sources-$Version.tar.gz"
Copy-Item $ThirdPartySources $named -Force
$args += $named
# Before SHA256SUMS is made from this list, so the sums cover the source too.
if ($athenaSourceName) {
    $named = Join-Path $bin $athenaSourceName
    Copy-Item $AthenaKernelSource $named -Force
    $args += $named
}
foreach ($b6 in $show618) {
    $named = Join-Path $bin $b6.SourceName
    Copy-Item $b6.Source $named -Force
    $args += $named
    $named = Join-Path $bin "mt76x8-wlan-techo5-$($b6.Dev)618-$Version-source.tar.xz"
    Copy-Item $b6.WifiSource $named -Force
    $args += $named
}
if ($ubootSourceNamed) { $args += $ubootSourceNamed }
if ($skylightSourceName) {
    $named = Join-Path $bin $skylightSourceName
    Copy-Item $SkylightKernelSource $named -Force
    $args += $named
}
if ($thinkSmartSourceName) {
    $named = Join-Path $bin $thinkSmartSourceName
    Copy-Item $ThinkSmartKernelSource $named -Force
    $args += $named
}
if ($ThinkSmartLk2ndSource) {
    $named = Join-Path $bin $thinkSmartLk2ndSourceName
    Copy-Item $ThinkSmartLk2ndSource $named -Force
    $args += $named
}
# SHA256SUMS: for checking a download by hand. No installer reads it — the signed manifest covers
# every file one of them fetches, and an unsigned list of checksums is no check against whoever served
# the files it describes.
$files = @($args | Where-Object { $_ -is [string] -and (Test-Path -LiteralPath $_ -PathType Leaf) })
$sums = $files | ForEach-Object { "$((Get-FileHash -Algorithm SHA256 $_).Hash.ToLower())  $(Split-Path -Leaf $_)" }
$sumsFile = Join-Path $bin 'SHA256SUMS'
[IO.File]::WriteAllText($sumsFile, ($sums -join "`n") + "`n")
$args = @($args[0..2]) + $sumsFile + @($args[3..($args.Count - 1)])
# A version with a suffix (-rc.1, -beta) is a prerelease whether or not -Prerelease was given: GitHub
# otherwise makes it /releases/latest, which is what the installers and every unit's updater follow.
if ($Prerelease -or $Version -match '-') { $args += '--prerelease' }
& gh @args
if ($LASTEXITCODE -ne 0) { throw 'gh release create failed' }

# The dev channel moves forward with every release, stable ones too, so it never offers something
# older than a unit already runs: Install then refuses it and the card never clears (techo5 issue #42).
# It never moves back: a stable release after a newer prerelease leaves dev on the prerelease. Its
# manifest names this release's own files, so only the manifest and its signature move.
function Get-VersionRank([string]$v) {
    if ($v -notmatch '^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.]+))?') { return $null }
    [pscustomobject]@{ Core = [version]"$($Matches[1]).$($Matches[2]).$($Matches[3])"; Pre = $Matches[4] }
}
function Test-VersionNewer([string]$a, [string]$b) {
    $x = Get-VersionRank $a; $y = Get-VersionRank $b
    if (-not $x -or -not $y) { return $true }
    if ($x.Core -ne $y.Core) { return $x.Core -gt $y.Core }
    if (-not $x.Pre) { return [bool]$y.Pre }
    if (-not $y.Pre) { return $false }
    return [string]::CompareOrdinal($x.Pre, $y.Pre) -gt 0
}
$devVersion = $null
try { $devVersion = ((& gh release download dev --repo $repo -p manifest.json -O - 2>$null) -join "`n" | ConvertFrom-Json).version } catch { }
if (-not $devVersion -or (Test-VersionNewer $Version $devVersion)) {
    & gh release upload dev (Join-Path $bin 'manifest.json') (Join-Path $bin 'manifest.json.sig') --repo $repo --clobber
    if ($LASTEXITCODE -ne 0) { throw "published, but the dev channel was not updated: upload manifest.json and manifest.json.sig to the dev release by hand" }
    Write-Host "dev channel: $Version (was $devVersion)"
} else {
    Write-Host "dev channel left on $devVersion, which is newer than $Version"
}

# Every boot image published has to be named in the signed manifest. An installer will not use a boot
# image the manifest does not cover, so one that is missing from it is published but unusable — which
# is exactly what happened to the 1st gen Show's boot image on v0.7.6, uploaded by hand after the
# release was made. The names come back from the release itself, so an upload by hand is caught by
# re-running this. SHA256SUMS is checked too, so what people verify by hand stays complete.
$published = @(& gh release view $Version --repo $repo --json assets -q '.assets[].name')
$named = @((Get-Content (Join-Path $bin 'manifest.json') -Raw | ConvertFrom-Json).assets.PSObject.Properties.Name)
$unsigned = @($published | Where-Object { ($_ -like 'techo5-boot-*' -or $_ -like 'techo5-deck-*' -or $_ -like 'techo5-system-*' -or
    $_ -like 'techo5-store-*' -or $_ -like 'techo5-installer-*' -or $_ -like 'techo5-uboot-*.bin') -and $named -notcontains $_ })
if ($unsigned) {
    throw "published, but these are not named in the signed manifest and nothing will trust them: $($unsigned -join ', ')"
}
$listed = @(Get-Content $sumsFile | ForEach-Object { ($_ -split '\s+', 2)[1].Trim() })
$missing = @($published | Where-Object { $_ -ne 'SHA256SUMS' -and $listed -notcontains $_ })
if ($missing) {
    throw "published, but these assets have no checksum in SHA256SUMS: $($missing -join ', ')"
}

# The add-on catalog goes out with every release (tools/sign-catalog.ps1): signed from the techo5-addons
# checkout and published on its own "addons" release, which moves its expiry on even when it has not
# changed, and attached here as well, all four files (catalog-v2.json, catalog.json and their .sig
# files: format 2, and format 1 for devices that read only that). After the checks above, which are
# about the firmware's own files: the catalog carries its own signatures and is not in SHA256SUMS.
& (Join-Path $PSScriptRoot 'sign-catalog.ps1') -SignKey $SignKey -Go $Go -Repo $repo -Release $Version -Catalog $AddonCatalog -FirstFormat2:$FirstFormat2Catalog
Write-Host "published: https://github.com/$repo/releases/tag/$Version"
