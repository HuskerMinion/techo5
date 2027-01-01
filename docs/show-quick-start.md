# Putting TECHO5 on an Echo Show

This page covers the Echo Show 5 (1st and 2nd gen) and the Echo Show 8 (1st gen). The Show 8 2nd gen
installs a different way. It has its [own guide](install-athena.md).

The unlock is the hard part. After that the installer does the work and you mostly watch.

One warning first. Unlocking an Echo uses a bootloader exploit, and it wipes the device. If something
goes wrong it can brick it. So use a unit you can live without, keep it plugged into the wall, and don't
pull the USB cable while anything is being written.

## What you'll need

- The Show and its power adapter.
- A USB cable that carries data. Lots of cables only charge, and those won't work.
- A Windows, Linux or Mac computer with Python 3, git, `adb` and `fastboot`.
  [Getting started](getting-started.md#set-up-your-computer-once) has the one-time setup.
- Home Assistant with the ESPHome integration. It's built in.

## Step 1: Unlock it

The unlocks aren't my work. R0rt1z2 and others did them on XDA, and their threads walk you through it:

- Echo Show 5 2nd gen: [amonet-cronos](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-2nd-gen-2021-cronos.4772596/)
- Echo Show 5 1st gen: [amonet-checkers](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-1st-gen-2019-checkers.4762900/)
- Echo Show 8 1st gen: [amonet-crown](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-1st-gen-2019-crown.4766687/)

Got a new Show? Check the thread for which firmware can be unlocked before it reaches the internet. An
update can close the door.

On a Show 5 2nd gen, use amonet v2.0.1. An older one looks like it worked, but the bootloader
stays locked. You won't find out until the installer gets refused.

When the unlock is done, the Show boots into TWRP. That's where you want it.

## Step 2: Download the LineageOS zip for your Show

LineageOS never actually runs. TECHO5 just borrows its Wi-Fi and Bluetooth drivers, and only the
**2026-09-04** build's drivers fit. Newer builds aren't supported yet. If you grab the wrong one, the
installer stops and tells you.

- Echo Show 5 2nd gen: [lineage-18.1-20260904-UNOFFICIAL-cronos.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-cronos-v0.4)
- Echo Show 5 1st gen: [lineage-18.1-20260904-UNOFFICIAL-checkers.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-checkers-v0.7)
- Echo Show 8 1st gen: [lineage-18.1-20260904-UNOFFICIAL-crown.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-crown-v0.5)

Leave it in your Downloads folder. You don't flash it yourself.

## Step 3: Run the installer

Keep the Show in TWRP and plug it into your computer. Then open a terminal and run:

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 tools/install-show.py --lineage-zip lineage-18.1-20260904-UNOFFICIAL-cronos.zip --wifi "Your Wi-Fi name"
```

Swap in your own zip's name and your Wi-Fi's name. On Windows, type `python` instead of `python3`.

It'll ask for your Wi-Fi password and what to call the Show in Home Assistant. Then it shows a summary
and asks once more before it erases anything. After that, sit back. It backs up the Show, checks every
download, installs TECHO5 and waits for the first boot. It tells you what it's doing the whole way.

Hang on to the `backups` folder it makes. Your Show's backup is in there, and so is the key Home
Assistant needs.

On Linux it checks the serial console before it changes anything. If it says you're not in the `dialout`
group, answer `n`, add yourself, log out and back in, and run it again. If it's only ModemManager, stop it in
another window and answer `y`.

When it's done, the Show walks you through a short first run on its own screen. Then the clock comes up.

## Step 4: Add it to Home Assistant

In Home Assistant, go to Settings → Devices & services. The Show should be waiting under Discovered.
Click Add and paste in the key the installer printed. Missed it? It's in
`backups/<your Show>/home-assistant.key`.

Last thing: open the device's ESPHome entry, click Configure, and turn on **Allow the device to perform
Home Assistant actions**. Radio favorites and a few other things need it.

From here, updates come through Home Assistant's update card like anything else. Photos, weather,
cameras, music and the rest are in [Setting it up](setup.md).

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The installer says "restricted on locked hw" | The bootloader is still locked. On a Show 5 2nd gen it's usually an old amonet: flash v2.0.1 in TWRP and run the installer again. On a Show 5 1st gen, TWRP 3.2.3 can mean an old unlock too: install the latest one from its thread in step 1, then run the installer again. |
| It stopped partway through | The Show isn't lost. The installer says how far it got, and [If the install stops at the slot store](install.md#if-the-install-stops-at-the-slot-store) gets you the rest of the way. |
| Home Assistant doesn't find it | Add the ESPHome integration by hand with the Show's IP address and port 6053. |
| You want LineageOS back | TWRP stays on the Show. Boot into it and flash the LineageOS zip and LineageOS's boot image ([details](install.md#troubleshooting)). |

Stuck on something else? Open an issue or a discussion on GitHub and paste what the installer said. The
more of its output you include, the quicker we can sort it out.

Want to do every step by hand, or install from a running LineageOS? That's all in
[install.md](install.md).
