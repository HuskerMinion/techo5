# Moving an Echo Spot to Linux 6.18

This is for an Echo Spot (1st gen, 2017) that already runs TECHO5. If yours doesn't yet, start with
[Getting started](getting-started.md).

TECHO5 normally runs on the Spot's old 4.9 kernel. This moves it to TECHO5's own Linux 6.18 kernel. You
get a current kernel. Your settings and your Home Assistant setup stay as they are.

It's optional. Your 4.9 system stays on the Spot next to the new one, and one command takes you back.

One warning. The installer writes the Spot's boot partition. Keep the Spot plugged in until it's done,
even if the screen goes dark for a while.

I've run it on one Spot so far. Spots came with a few different screens, and I've only tried one of them.
I haven't tried WPA3 Wi-Fi on 6.18 either.

## What you'll need

- A computer with Python 3, git and `ssh`, on the same network as the Spot.
- SSH switched on. In Home Assistant, turn on the Spot's **SSH** switch and send your public key with the
  [ssh_keys action](actions.md#set-the-ssh-authorized-keys).
- The Spot's IP address.
- A micro-USB cable that carries data, plus `fastboot` on the computer. You only need them if something
  goes wrong, but have them ready. The Spot's micro-USB port is under its back cover.

## Step 1: Check first

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 tools/install-spot618.py --host <address> --ssh-key ~/.ssh/<your key> --dry-run
```

On Windows, type `python` instead of `python3`. This makes every check and writes nothing. If it stops,
it tells you why.

## Step 2: Install

Run the same command without `--dry-run`:

```
python3 tools/install-spot618.py --host <address> --ssh-key ~/.ssh/<your key>
```

It asks you to type `INSTALL` before it writes anything. Then it saves the Spot's 4.9 boot image, copies
the new system over, and restarts the Spot. That takes a few minutes. If 6.18 is
slow to answer, the installer waits up to 25 minutes. Let it finish.

Hang on to the `backups` folder it makes inside this `techo5` folder. Your Spot's own 4.9 boot
image is in there, and the rescue below needs it.

Leave the Spot alone for about five minutes after it comes back. The new kernel is on trial until then.
If the system starts but never settles, the Spot goes back to 4.9 by itself after three tries. That can
take 45 minutes. I haven't seen it happen on a Spot yet.

## If your hardware isn't supported yet

Spots don't all have the same parts. The installer reads yours before it writes anything: the screen, board
revision, CPU supply, speaker codec, microphones, light sensor, camera and touch chip.

| Result | What it means | What you can do |
| --- | --- | --- |
| Tested | It runs on a real Spot. | Install. |
| Built, not tested | 6.18 has what the part needs, but nobody has run it. | Install as a tester, if you want to. |
| Not supported | 6.18 can't use it, or it isn't safe to try. | Stay on 4.9 and open an issue. |

The CPU supply is never tried: a wrong guess there can damage the unit. The Spot only says which one it has
for a while after it starts. If the installer can't find it, restart the Spot and run the installer again within
a few minutes.

The `--dry-run` in step 1 shows your results without writing anything.

To test a part that is built but not tested, run the installer without `--dry-run`. It tells you what could
go wrong and asks you to type `UNTESTED`. In a script, pass `--untested-parts` instead.

Nothing is erased, and your 4.9 system stays on the Spot. To go back, run this on the Spot:

```
/usr/local/bin/techo5 tools kernel restore --to-4.9
```

If 6.18 never answers, see [If something goes wrong](#if-something-goes-wrong).

Please tell us how it went, worked or not. Check that it starts, the screen and touch work, it plays sound and
hears you, stays on Wi-Fi, takes an update from Home Assistant and comes back after a restart.

[Open an issue](https://github.com/HuskerMinion/techo5-spot/issues/new) and paste the text of
`parts-report.txt` into it. It is in your `backups` folder, in the folder for your Spot. Don't paste what the
terminal printed: it can show your serial number. The installer also prints a link with the form filled in. A
dry run saves no file, so paste only the report it prints.

## Going back to 4.9

Log in to the Spot as `root` over SSH and run:

```
/usr/local/bin/techo5 tools kernel restore --to-4.9
```

The Spot restarts into 4.9 by itself. It remembers your choice, so no update moves it to 6.18 again.

On 6.18, `rebootto recovery` and `rebootto bootloader` only restart the Spot. If it doesn't start, use
[the rescue](#the-rescue).

Want 6.18 back later? Run the installer again. It asks you to type `CHOOSE-6.18` first. It
asks the same if 6.18 failed its trial before.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The installer stopped at a check, before it saved the boot image | Nothing on the Spot was changed. Fix what it says and run it again. |
| The installer stopped later, and 4.9 still runs | Don't restart or unplug the Spot. Run the installer with `--abort` in place of `--dry-run`, and type `ABORT` when it asks. It puts the 4.9 boot image back and clears the trial. |
| The installer ended before 6.18 answered | If it printed a `--finish-choice` command, run that once the Spot is on 6.18. If the Spot is back on 4.9, use `--abort`. |
| TECHO5 comes up, but the Spot restarts about every 15 minutes | Leave it alone for 45 minutes. It should go back to 4.9 by itself. |
| The screen stays dark, or the Spot restarts before TECHO5 comes up | Use the rescue below. |

### The rescue

1. Take the back cover off and connect the Spot's micro-USB port to your computer.
2. Unplug the Spot's power. Hold **Volume Down** alone and plug the power back in. Keep holding until the
   screen shows FASTBOOT mode.
3. Check that the computer sees the Spot. This should answer `ROOK`:
   ```
   fastboot getvar product
   ```
4. Put the 4.9 boot image back. Run this in the `techo5` folder you installed from. Your Spot's folder in
   `backups` is named after its serial number:
   ```
   fastboot flash boot backups/<serial>/way-back-4.9.img
   ```
   Then unplug the power, wait 10 seconds, and plug it back in without holding any button.
5. When the Spot is back on the network, run the installer once more with `--abort`, so its records say
   it's on 4.9 again.
