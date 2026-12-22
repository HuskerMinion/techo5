# Add-ons on the Panel

The [Panel](panel.md) runs add-ons as WebAssembly modules inside `echod`, under
[wazero](https://wazero.io). An Echo runs each add-on as a program of its own, as a user of its
own, and the kernel does the containing; the Panel is an ordinary Android app and can do neither —
so the runtime that executes the add-on contains it instead. The add-on sees the same API, the
same frames, and the same consent model either way.

## How a Panel add-on runs

`feature/addons` is built for the Panel with `wasmHost` on. The supervisor is the same one an Echo
runs — same states, same restart backoff, same log, same card on the setup page — but where an
Echo `exec`s the add-on's binary, the Panel starts a wasm module:

- **Memory** is capped at the manifest's `memory_mb`, as a hard wasm limit the module cannot grow
  past: the same bound the Echo's address-space limit gives a program, and an add-on that wants
  more dies on its own, alone, and is restarted with the usual backoff. The interpreter's own cost
  grows with the module — measured on a Panel at about 24 times its size — so the host keeps what
  bounds it honest: a module is compiled once and its decode reused across the add-on's restarts
  and freed when the supervisor is done with it; a module bigger than 32 MB is not read at all;
  and the memory check before a start weighs the cap plus the estimated decode against the
  device's free memory, which is also the bound that holds for a dev folder add-on, since it has
  no install-time check behind it.
- **No filesystem.** The module gets no preopens: it cannot read the app's folder, another add-on's
  settings, or anything else on the device. What it may keep is what it is granted through the API.
- **No sockets, no ports.** A module has no network at all — its only stream is the one to the
  daemon — so the firewall and the per-add-on user are not in play, and a manifest's `ports` ask
  nothing on a Panel.
- **The API is its standard input and output.** The daemon bridges the module's stdin and stdout
  to the same `serve.Server` an Echo serves over a socket: same framing, same per-request checks
  against the grant. On an Echo the kernel says which add-on is at the other end of the socket
  (`SO_PEERCRED`); here the identity is stronger, not weaker — the daemon started this very module
  and hands its grant to exactly one stream, and a sandboxed module has nowhere else to send it.
  The module's stderr is its log, as a program's would be.

A module that traps, runs out of memory, or exits is handled exactly as a program that exits: the
supervisor notices and restarts it. One caveat wasm cannot fix: a module that spins forever without
ever calling the host cannot be interrupted from outside; a well-behaved add-on waits on the API
between things to do, and stopping it closes the stream under it. And the waiting is literal: on
wasip1 the read that waits for the next frame parks the whole module — there is one thread and no
preemption — so an add-on's own timers do not fire while it waits on the API. An add-on that needs
something to happen at a time asks the device to keep that time (the timers API) or answers when
the device comes to it; a `time.Ticker` of its own only runs between frames, which is enough for
tidying up after a call and not enough for a schedule.

Nothing about the wire protocol changed for any of this: an Echo add-on and a Panel add-on speak
byte-for-byte the same [API](addon-api.md).

The card is the same card, so what the owner does from it works here too — including the sounds they
upload for an add-on granted `sound.upload`: the WAVs sit in the add-on's folder in the app's files,
which the daemon alone writes, and the module only names one to play. It never reads that folder; it
has no filesystem to read it with.

## Trying one: the dev folder

The catalog does not offer wasm artifacts yet — no catalog entry names the Panel as a family — so
the way to run an add-on on a Panel today is the dev folder: a folder the daemon reads at startup
for add-ons the owner put on the device by hand. The card has no "Install your own add-on" section
either: that path (setup page, `own.go`) fetches a program and runs it as a user of its own, which
Android does not allow; a Panel runs catalog modules and the dev folder. It is a Panel thing only:
on an Echo the daemon is root, and a hand-dropped add-on would run as root with no consent card, so
the dev folder is not read there at all (dev.go).

```
addons-dev/<id>/addon.json   the manifest, read as the catalog's pinned one is
addons-dev/<id>/<program>    the wasm module its command names, beside it
```

It lives in the app's own files folder (`/data/data/<the app>/files/addons-dev`), and each folder
in it is loaded as an installed add-on is:
the same supervisor, the same card, the same API grant, the same log. Putting the folder there is
the owner's agreement to what the manifest asks — there is no box to tick for a file they copied
in themselves — so everything the manifest declares is granted, except a manifest that asks to run
as root, which a Panel cannot do and will not start. A dev add-on is not the catalog: nothing is
downloaded, nothing is pinned, nothing updates, and an id that clashes with an installed add-on
loses to the installed one. Its enabled switch holds for the run, and Remove stops it and forgets
it without touching the folder: the folder coming back means the add-on comes back, and deleting
the folder is the removal that lasts. What the add-on keeps — its state, its log, its settings —
the daemon writes beside it, in that same folder, so one `adb pull` of it is everything.

How the file gets there depends on the device: on a rooted one, `adb push` into the app's files
folder is enough. A setup-page upload is the obvious next step and is not built yet.

## Building an add-on for the Panel

Compile it to `wasm` with the wasip1 system interface — for Go, `GOOS=wasip1 GOARCH=wasm` — and
use [`echod/pkg/addonapi`](../echod/pkg/addonapi) as always. Nothing in the client changes: the
host starts the module with `TECHO5_ADDON_STDIO=1`, and `addonapi.Dial` picks the stdio transport
when it sees it and no socket is named. The module's `_start` is its `main`, as any wasip1 program.

The daemon's own build carries the host: wazero is pure Go, and an Android app may not execute
memory it wrote, so on a Panel wazero always runs its interpreter — never its compiler — and the
one Panel binary works on every device it supports.

## Where the code is

- `echod/pkg/addonapi/stdio.go` — the stdio transport (`NewRW`, and the `TECHO5_ADDON_STDIO` hook
  in `Dial`).
- `echod/pkg/addonapi/serve/pipe.go` — `ServePipe`: one add-on's API over one stream.
- `echod/internal/feature/addons/wasm_panel.go` — the host: start a module, bridge its stdio,
  cap its memory, stop it.
- `echod/internal/feature/addons/dev.go` — the dev folder.
- `echod/internal/feature/addons/root_panel.go` — where a Panel keeps add-on folders.

The research behind the choice — why exec is impossible on Android 10+, why the alternatives
(termux-style, a second process, a VM) do not fit an app — was argued out with a standalone
prototype before any of this was written; the argument is in `COORDINATION-android-addons.md` and
the prototype lives beside it.
