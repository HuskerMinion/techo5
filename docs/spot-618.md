# Moving an Echo Spot to Linux 6.18

This is for an Echo Spot (1st gen, 2017) that already runs TECHO5. If yours doesn't yet, start with
[Getting started](getting-started.md).

TECHO5 normally runs on the Spot's old 4.9 kernel. This moves it to TECHO5's own Linux 6.18 kernel. You
get a current kernel, and the GPU draws the screen. Your settings and your Home Assistant setup stay as
they are.

It's optional. Your 4.9 system stays on the Spot next to the new one, and one command takes you back.

One warning. The installer writes the Spot's boot partition. Keep the Spot plugged in until it's done,
even if the screen goes dark for a while. I've run it on one Spot so far.

## What you'll need

- A computer with Python 3, git and `ssh`, on the same network as the Spot.
- SSH switched on. In Home Assistant, turn on the Spot's **SSH** switch and send your public key with the
  [ssh_keys action](actions.md#set-the-ssh-authorized-keys).
- The Spot's IP address.
- A micro-USB cable that carries data, plus `fastboot` on the computer. You only need them if something
  goes wrong, but have them ready.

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
the new system over, and restarts the Spot. That takes a few minutes.

Hang on to the `backups` folder it makes. Your Spot's own 4.9 boot image is in there, and the rescue
below needs it.

Leave the Spot alone for about five minutes after it comes back. The new kernel is on trial until then.
If the system starts but never settles, the Spot goes back to 4.9 by itself after three tries.

## Going back to 4.9

Log in to the Spot as `root` over SSH and run:

```
/usr/local/bin/techo5 tools kernel restore --to-4.9
```

The Spot restarts into 4.9 by itself. It remembers your choice, so no update moves it to 6.18 again.

Want 6.18 back later? Run the installer again. It asks you to type `CHOOSE-6.18` first.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| The installer stopped and 4.9 still runs | Run the installer with `--abort` in place of `--dry-run`. It puts the 4.9 boot image back and clears the trial. |
| The installer ended before 6.18 answered | If it prints a `--finish-choice` command, run that once the Spot is on 6.18. |
| The screen stays dark, or the Spot keeps restarting | It can't fix that by itself. Use the rescue below. |

### The rescue

1. Connect the Spot's micro-USB port to your computer.
2. Unplug the Spot's power. Hold **Volume Down** alone and plug the power back in. Keep holding until the
   screen shows FASTBOOT mode.
3. Put the 4.9 boot image back. Your Spot's folder in `backups` is named after its serial number:
   ```
   fastboot flash boot backups/<serial>/way-back-4.9.img
   ```
   Then unplug the power, wait 10 seconds, and plug it back in without holding any button.
4. When the Spot is back on the network, run the installer once more with `--abort`, so its records say
   it's on 4.9 again.
