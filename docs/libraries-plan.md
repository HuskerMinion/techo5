# TECHO5 Libraries plan

Shared folders on the network that add-ons can read, without copying anything onto the device first:
a NAS, the Home Assistant Samba add-on, a folder shared from a PC. The owner adds a share once on the
setup page; each add-on that wants files is given one folder of it, read only or read and write; the
device does the network side itself, so the share's password never reaches an add-on.

**Status:** stage 1 (`library1`, read only) shipped in v1.6.63; the add-on side is in
[addon-api.md](addon-api.md#libraries-library1), where ops name a folder with `use`, not `library`.
Stage 2 (`library.write`) is not built. The plan below is kept for history; the owner answered its
questions on 2026-12-03 (below). Asked for by [media] for Games
(2026-12-02); the owner decided it belongs in TECHO5 itself, since more add-ons than Games will want
files (recipes, photos, music).

## Why

- **The devices are small.** A Show 8 2nd gen with Games installed has about 1 GB left on `/data`; a
  Dot has less. A game collection, a photo library or a recipe archive does not fit, and an add-on
  that keeps its own copy wears the flash writing it.
- **One setup, every add-on.** Without this, each add-on asks for the share's address, user and
  password in its own settings, and every one of them holds the password.
- **Upload steps go away.** Today Games 0.1 has its own upload page; with a library the files are
  already where the owner keeps them.

## Goals and non-goals

Goals:

1. **Any SMB share** (SMB 2 and 3: every NAS of the last decade, Windows and macOS shares, Samba on
   Linux and in Home Assistant). WebDAV later, behind the same API.
2. **The password stays on the device**, root's only, never sent to an add-on, never shown again on the
   page, never in logs, settings copies or shared settings.
3. **Up to two folders per add-on, by the owner's choice,** each read only or read and write, on the consent screen
   and the add-on's card, like every other capability.
4. **Large files without copying:** a 700 MB disc image is read in ranges, as the add-on needs it.
5. **A cache TECHO5 manages** for files an add-on reads again and again, held to a size, so the flash
   is written once per file and not every time.
6. **No new device settings** beyond the libraries themselves; the cache has a fixed limit.
7. **The Shows and the Spot** to start (owner, 2026-12-03); not the Dots.

Not goals: mounting shares in the kernel (no CIFS, no root for add-ons), shares on the internet
(LAN only, as image fetches are), SMB 1 (insecure and off by default everywhere now), the device's
own features reading libraries (photos for the clock, say; possible later, not in this plan).

## On the setup page

**Libraries,** a card of its own on the System tab:

- **Add a library:** a name ("NAS games"), the share as `\\host\share` or `smb://host/share`, a folder
  inside it (optional), user and password (optional, for a guest share). **Test** before saving: the
  device connects, signs in, lists the folder, and says what went wrong in plain words: "Can't reach
  nas.local from this device (port 445 closed or blocked: a device on an IoT network often can't reach
  the home network)", "The share said the user or password is wrong", "There is no share 'games' on
  nas.local", "Signed in, but the folder 'roms' isn't there". Saved only after a test that passed.
- **Each library** shows its name, where it is, whether it was reachable at the last look, and which
  add-ons use it. Edit asks for the password again only to change it (blank keeps it); Remove asks
  first and names the add-ons that will lose it.
- **Storage:** space on the device now (free, TECHO5's own, each add-on's state folder, the library
  cache), and **Free up space**, which empties the cache.

**On an add-on's card,** for an add-on granted a library: which library and folder it is given for
each use its listing names (at most two, say Games' ROMs read only and its saves read and write), a
choice of the owner's libraries and a folder in it, read only or read and write as the listing asks.
Changing it restarts the add-on, as a changed setting does.

## Consent

Two capabilities, each a line of its own on the consent screen, in bold, as `ha.read` is: they reach
past the device.

- `library.read`: **"Reads the files in one folder of your network libraries, which you choose."**
- `library.write`: **"Reads, adds, changes and deletes files in one folder of your network libraries,
  which you choose."** (needs `library.read`)

An add-on's `addon.json` names what it wants folders for, at most two, each shown under the line:

```json
"libraries": [
  {"id": "roms",  "for": "Your game collection (.nes, .gba, .chd and the like)", "write": false},
  {"id": "saves", "for": "Saved games, so they follow you between devices", "write": true}
]
```

The owner picks each folder after installing, on the card; until then the add-on is told it has none
(`library.status` answers `none` for it) and runs without it. Every op below names which one
(`"library": "roms"`).

## The API (`library1`)

Ops on the add-on's JSON socket, every path relative to its folder (`..`, absolute paths and links
out of it refused):

- `library.status` → `{"library": "NAS games", "state": "ok" | "unreachable" | "none", "write": false}`,
  and a `library.state` event when it changes (the NAS went to sleep, the owner chose another folder).
- `library.list {"path": "snes", "cursor": "…"}` → up to 500 entries `{name, dir, size, mtime}` and a
  cursor for the rest. Hidden and system files are left out.
- `library.stat {"path": "snes/zelda.sfc"}` → `{size, mtime, dir}`.
- `library.open {"path": "psx/ff7-disc1.chd"}` → `{"handle": 7, "size": 712000000}`; `library.close`.
- With `library.write`: `library.create`, `library.write` (through the data socket), `library.rename`,
  `library.delete`, `library.mkdir`.

**Reads go over a data socket,** not the JSON one: base64 in 64 KB messages, at 20 a second, would take
minutes for one disc. The add-on gets a second socket, `files.sock` (as `audio.sock` is for `panel`),
with a small binary protocol: `read handle offset length` (up to 1 MB) answered with the bytes. Reads
of one handle may be in flight together, so an emulator reading ahead is not held to one round trip at
a time.

**Cache.** `library.open` with `"keep": true` asks for the file to be kept: the device reads it from
the share once into the cache, and later opens of the same file (same size and mtime) read from the
cache, with no network. Without `keep`, reads go to the share each time and nothing is written to
flash. An add-on that opens a file it will read many times (a game) asks `keep`; one that shows a photo
once does not.

## The cache

- **Where:** `/data/techo5-libraries/cache`, root's, outside every add-on's folder; files named by a
  hash of library, path, size and mtime, so a changed file on the share is fetched again.
- **How big:** a fixed limit, no setting (owner, 2026-12-03): the smaller of 4 GB and a third of the
  space free when the device starts, never leaving less than 500 MB free. Least recently opened goes
  first.
- **Shared:** two add-ons given the same folder share cached files; an add-on only ever opens paths in
  its own folder, so it cannot tell what another cached.
- **Free up space** on the page empties it; removing a library removes its files.

## Security

- The password is kept in `/data/misc/techo5/libraries.json`, root's and 0600, like add-ons' secret
  settings; there is no hardware key on these devices to encrypt it with, so the file's owner and mode
  are what keep it. It is never sent back to the page (the field shows "kept"), never logged, never in
  `state.json`, the settings copy or a shared settings file.
- Connections are made by the daemon, through the LAN-only dialer image fetches use (`netguard`): a
  library's host must be a LAN address (or a name that resolves to one), never the device itself.
- An add-on reaches only its folder: paths are cleaned and checked on every op, and a link on the share
  that leads out of the folder is refused.
- SMB 2 and 3 only, signing required when the server offers it, SMB 3 encryption used when it does.
- Library ops count toward the add-on's rate like any other op; the data socket has its own limits
  (handles open at once, reads in flight, bytes a second) so one add-on cannot starve the device's
  network.

## Storage wear, per day

- **Reads without `keep`:** nothing written.
- **The cache:** each file is written once when first kept, and again only if it changes on the share.
  A Games owner who adds 20 SNES games (about 40 MB) writes 40 MB once; a PS1 disc kept is 700 MB once.
  In daily use, after the first plays, near nothing. The page's Storage view says how much the cache
  wrote today, beside TECHO5's own (35 MB a day baseline).
- **Write access:** what the add-on writes goes to the share, not to flash.

## Languages

The setup page's new words and the two consent lines in every language with a catalog, as every web_
key is (`TestCompleteCatalogsHaveEveryKey`).

## Testing

- A fake SMB server in the tests (go-smb2's server side, or a small in-memory one) for the API, the
  path checks and the cache; no network.
- The fake daemon (`techo5-addon-fake -library DIR`) serves a local folder as the add-on's library, so
  add-on authors need no share.
- On devices: the owner's NAS from a Show 8 2nd gen on the IoT VLAN, the Home Assistant Samba add-on,
  a Windows share; a Dot 3 for memory use; a share that goes away mid-read.

## Rollout

1. **Stage 1 (`library1`):** read only: setup-page Libraries with Test, `library.read`, list/stat/open,
   the data socket, the cache, Storage with Free up space. Games is the first user, written by [media]
   against the fake daemon first.
2. **Stage 2:** `library.write`.
3. **Later, if asked:** WebDAV, and the device's own features reading a library (clock photos, music).

## Building it

- SMB in userspace with `github.com/cloudsoda/go-smb2` (BSD-2, the maintained fork of
  hirochachacha/go-smb2, which rclone uses), checked for size: it goes into every build that runs
  add-ons.
- New: `feature/libraries` (the libraries, the connections, the cache), the setup page section,
  `pkg/addonapi` ops and the data socket, `addonhost` wiring, catalog level `library1` and the two
  capabilities, fake daemon support.

## Decisions (owner, 2026-12-03)

1. **The Shows and the Spot** to start, not the Dots.
2. **The cache has a fixed limit,** the size above, with no setting.
3. **Up to two folders per add-on,** each read only or read and write.
