# Copying Amazon's engine from an update file, on your computer

[Alexa with Amazon's own engine](setup.md#alexa-with-amazons-own-engine) has the setup page read Amazon's
update file through your browser. With a full update file, 2 GB or more, that can take 20 minutes or
longer, and it can end in "Could not read this file" without saying why.

This page does the reading on your computer instead. You rebuild the system image from the update file,
take out only the files the engine needs, and copy that small folder to the device. It's the same copy the
setup page makes, and it takes a few minutes. Try the setup page first; use this if it's too slow or fails.

It works on macOS, Linux and Windows (through WSL).

## What you'll need

- The device with TECHO5 on it, and its IP address.
- **SSH on the device**, with your public key on it: send the key with the
  [`ssh_keys` action](actions.md#set-the-ssh-authorized-keys) and turn on the device's SSH switch.
  Below, `KEY` is your private key file and `DEVICE` is the device's IP address.
- Amazon's **full** update file for this exact model (`update-kindle-<model>-….bin`). An incremental
  update won't work. Where you get it is up to you; TECHO5 doesn't point to one.
- A computer with Python 3 and about 4 GB free.
- `debugfs`, from the e2fsprogs package (step 2).

On Windows, do everything in [WSL](https://learn.microsoft.com/windows/wsl/install) and follow the Linux
steps. Your Windows files are under `/mnt/c/…` there.

## Step 1: Rebuild the system image

The update file is a zip. Inside, `system.new.dat` holds the system partition in pieces, and
`system.transfer.list` says where each piece goes. This puts them back in place as `system.img`, about 3 GB.
Set `BIN` to your update file.

```sh
python3 - <<'EOF'
import zipfile
BIN = "/path/to/update-kindle-model-build.bin"
z = zipfile.ZipFile(BIN)
L = z.read("system.transfer.list").decode().split("\n")
ver, total = int(L[0]), int(L[1])
cmds = [l.split() for l in L[4 if ver >= 2 else 2:] if l.strip()]
assert all(c[0] in ("new", "zero", "erase") for c in cmds), "incremental update: you need the full update file"
src = z.open("system.new.dat")
with open("system.img", "wb") as o:
    o.truncate(total * 4096)
    for c, spec in cmds:
        if c != "new":
            continue
        n = [int(x) for x in spec.split(",")]
        for a, b in zip(n[1::2], n[2::2]):
            o.seek(a * 4096)
            left = (b - a) * 4096
            while left:
                d = src.read(min(left, 8 << 20))
                assert d, "the update file ended early"
                o.write(d)
                left -= len(d)
print("done")
EOF
```

If the update has `system.new.dat.br` instead of `system.new.dat`, it's compressed with Brotli and this
doesn't read it. If the assertion about an incremental update fires, get the full file.

## Step 2: Take out the engine files

Install `debugfs`:

| System | Command |
| --- | --- |
| macOS | `brew install e2fsprogs`, then `D=$(brew --prefix e2fsprogs)/sbin/debugfs` |
| Linux (Debian, Ubuntu) | `sudo apt install e2fsprogs`, then `D=/sbin/debugfs` |
| Windows | In WSL, as Linux |

Then copy the engine, its libraries, the linker, the build file and the keyword models into a folder
called `sys`:

```sh
$D -R "ls /" system.img        # if you see a folder called system, put /system in front of every path below
mkdir -p sys/bin sys/local/models
$D -R "rdump /lib sys" system.img
$D -R "rdump /bin/linker sys/bin" system.img
$D -R "dump /build.prop sys/build.prop" system.img
$D -R "rdump /local/models/keyword sys/local/models" system.img
ls sys/lib/libpryon.so sys/bin/linker sys/local/models/keyword
```

Warnings about permissions or symlinks are fine. The `ls` at the end has to find all three paths. The folder
is a few hundred MB: 342 MB for one `cronos` update (Fire OS NS65751), and it varies with the update and the
device. Once it's copied, `system.img` and the update file can go.

## Step 3: Copy the folder to the device

The device has no `rsync`, so stream it with `tar`. Check that `/data` has room first with
`ssh -i KEY root@DEVICE 'df -h /data'`.

```sh
cd sys
tar -cf - . | ssh -i KEY root@DEVICE 'mkdir -p /data/misc/techo5/incoming && tar -xf - -C /data/misc/techo5/incoming'
cd ..
```

`/data/misc/techo5` is the store on Shows and the Spot. On a Dot it's `/store/techo5`: use that in place of
`/data/misc/techo5` here and in step 4.

## Step 4: Copy the engine into TECHO5

Try it first without writing anything:

```sh
ssh -i KEY root@DEVICE '/usr/local/lib/techo5/vendorwake-exec adopt --system /data/misc/techo5/incoming --store /data/misc/techo5 --dry-run'
```

It should say `dry-run (would adopt)` with a file count around 100 and a size of 30 to 65 MB. A line saying
the build was "not seen before" is only a note. If it reports a problem, stop and look at
[Problems](#problems).

Then run it for real, the same command without `--dry-run`:

```sh
ssh -i KEY root@DEVICE '/usr/local/lib/techo5/vendorwake-exec adopt --system /data/misc/techo5/incoming --store /data/misc/techo5'
```

To take other words from the same update file as well, add `--words` with their folder names, for example
`--words COMPUTER,ECHO`. The dry run lists the words the file holds as `found words`.

Clean up:

```sh
ssh -i KEY root@DEVICE 'rm -rf /data/misc/techo5/incoming'
```

**On a Dot**, also run `ssh -i KEY root@DEVICE 'rm -f /store/techo5/vendor-wake.on'`. Without it, the next
boot can copy the Dot's own engine over yours. The setup page does this for you; this route doesn't.

## Step 5: Pick it in Home Assistant

Pick **Alexa (Amazon's engine)** as the wake word on the device's Assist satellite. Until then it reads
**Alexa (Amazon, not set up)**. No reboot is needed. Turn SSH off again when you're done.

## Problems

| What you see | What it means |
| --- | --- |
| `incremental update` from step 1 | The file is a delta. Get Amazon's full update file for the same model. |
| `debugfs` says `Bad magic number in super-block` | The image isn't ext4, or step 1 didn't finish. Run step 1 again. |
| `no Pryon in this firmware` | The folder has no `lib/libpryon.so`. Check the paths from step 2, including `/system` in front. |
| `sh: rsync: not found` | The device has no `rsync`; use the `tar` command in step 3. |
| `vendorwake-exec: not found` | This image lacks the wake-engine helpers. Update TECHO5. |
