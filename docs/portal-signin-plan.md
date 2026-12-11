# Plan: signing in to a hotel or guest Wi-Fi page (captive portal)

Status: shipped in v1.6.57; the user guide is [Hotel and guest Wi-Fi with a sign-in page](setup.md#hotel-and-guest-wi-fi-with-a-sign-in-page). The follow-up at the end, setting a Show up from a phone, is not built. The plan is kept for history.

## Why

Some networks let a device on only after someone signs in on a web page: hotels, some campuses and some
guest networks. The Show has no browser, so today it joins such a network and gets nowhere. Two users
asked for this (a parent whose son takes a Show 5 to college, and someone who wants to take a Show 5
from hotel to hotel). Together with Tailscale it makes a Show something you can travel with.

## The idea, proven on a Show 5 (2026-11-29)

The Show joins the portal network as usual. For the sign-in it also opens a short-lived Wi-Fi hotspot of
its own and routes a phone's traffic out through its Wi-Fi link, as a travel router does. The phone's
browser shows the portal's page, as it does on any portal network. The portal sees only the Show, so
pressing Accept on the phone lets the **Show** on. The hotspot then goes away.

The Show passes no pages through and never sees what is typed. The phone talks to the portal, usually
over HTTPS.

What the bench test showed (Show 5 1st gen, with a fake portal on a second Show):

- Amazon's Wi-Fi driver on the MT7668 already makes an `ap0` interface next to `wlan0`, on its own phy.
  `iw list` reports `#{ managed, AP, P2P-client, P2P-GO } <= 2, total <= 2, #channels <= 2`, so the
  hotspot and the Wi-Fi link run at the same time, and can be on different channels.
- The hotspot has to be **2.4 GHz**. The radio is on the world regulatory domain, where 5 GHz channels
  are no-transmit (NO-IR) for an access point. Channel 6 worked while the link stayed on 5 GHz.
- Alpine's own `hostapd` 2.11 and `dnsmasq` 2.92 (armhf, v3.24 main) run with only libraries already in
  the image.
- The flow worked end to end. The phone joined, opened a site and got the portal page. Accept let
  the Show on: its own check URL answered 204, and HTTPS and Tailscale worked from the Show. The phone
  kept browsing through it.
- boot.sh's Wi-Fi watchdog restarts the supplicant when the address changes, which puts the saved
  network back. Holding `/run/techo5/wifi-setup` (the marker the screen's Wi-Fi page already sets) during
  the switch kept it quiet.

## Which devices

| Device | Hotspot (`ap0`) | Status |
|---|---|---|
| Echo Show 5 1st gen | Yes | Tested; on MT7668 boards the driver runs without its Wi-Fi Direct side by default (which nearby Apple devices' AirDrop flooded, #917) and switches it on for the hotspot, taking about half a minute |
| Echo Show 8 1st gen | Yes (same chip) | Check before release (same MT7668 driver reload behavior as Show 5) |
| Echo Spot (bcmdhd, BCM43569) | Yes: ap0 made from the link's phy, on the link's channel only (same channel concurrency, whatever iw says) | Tried by hand with a phone (2026-11-30); needs the driver's `disable_proptx=1` in `config.txt` beside its NVRAM (device.conf `WIFI_DRIVER_CONF`, written by boot.sh, its mark `/run/techo5/wifi-ap-ready`): with packet flow control on, the Spot's own packets on ap0 stall its Wi-Fi link. Never put ap0 in a bridge: the driver panics (skb_under_panic) |
| Echo Show 8 2nd gen (mt7663s) | Unknown | Check `iw list` |
| Skylight | Unknown (brcmfmac) | Check `iw list` |
| Echo Dot 3rd gen, Echo Input | Yes (same MT7668 and driver as the Show 5) | Tried by hand (hostapd, dnsmasq, the fence, a phone online); the password is spoken |
| Echo Dot 2nd gen, Echo 2nd gen (3.18) | Yes: p2p0 after `S` to `/dev/wmtWifi`, run by wpa_supplicant (mode=2) | Tried by hand on a Dot 2; needs kernel patch 0050 (its marker, `/sys/module/wlan_mt/parameters/techo5_ap_ie_checked`); the Echo 2nd gen has the same driver, untried |
| Echo 2nd gen on Linux 6.1 | Untried | Detection and a spoken notice only |
| Echo Dot 5th gen | Untried | Detection and a spoken notice only |

A device without a working hotspot gets only the detection and the message (step 1).

## How it works for the user

1. **Detection.** After joining a network, the daemon fetches a known "no content" URL over plain HTTP.
   If it gets anything other than a 204, the network wants a sign-in. Retry on each new association and
   every few minutes while the network is in that state.
   - The Wi-Fi page and a notice on the clock say *"This network wants you to sign in on a web page."*
   - On a device without a hotspot, it says to use the network's login option, register the device's
     Wi-Fi address (MAC, shown) or use a travel router.
2. **Sign in.** On devices that can, the notice has a **Sign in with your phone** button. It is a press
   on the Show's screen only: no Home Assistant action and no setup-page button.
3. **The hotspot.** It shows a network name (`TECHO5-<room>` or similar), a fresh random WPA2 password,
   and a QR code that joins it.
   - Join it on the phone. The phone's own portal check pops up the hotel's page, or the user opens any
     `http://` site.
   - Sign in there.
4. **Done.** The Show sees its check URL answer 204 and stops the hotspot. The screen says it's online,
   and the phone goes back to its own network.
   - The hotspot also stops after 10 minutes, or when **Cancel** is pressed.

There's no new setting: the button only shows when a portal is detected.

## Security

The aim is that the only new exposure is a WPA2 network that lasts a few minutes, whose password only
someone at the screen can read, and that leads nowhere except the network the Show is already on.

- **Started only by a press on the screen.** Never from Home Assistant, the setup page, the tailnet or by
  itself.
- **A new random password every time** (at least 12 characters), shown only on the screen. It is never
  logged, stored or sent to Home Assistant.
- **Short-lived.** It stops when the Show is online, after 10 minutes, on Cancel, or when the Wi-Fi link
  changes network. A reboot always comes back without it.
- **Nothing on the Show is reachable from the hotspot except DHCP and DNS.** An `ap0` INPUT chain allows
  udp 67 and udp/tcp 53 to the Show's hotspot address, and drops everything else. That keeps closed:
  the setup page, SSH, 6053, AirPlay, Spotify Connect, Sendspin, the camera, add-on ports, and ping
  beyond the gateway.
- **Forwarding is `ap0` → `wlan0` only.**
  - Never into `tailscale0` or `netbird0`, and never from `wlan0` back into `ap0` except replies
    (conntrack ESTABLISHED,RELATED).
  - This is what stops someone on the hotspot from reaching the owner's Home Assistant through the
    tailnet.
  - Use explicit rules, not the FORWARD policy, which is ACCEPT today. The hotspot's subnet is
    masqueraded out `wlan0` only.
  - IP forwarding is turned on only while the hotspot runs, and back off after.
- **The network's own gateway is open to the phone, on every port.** Many sign-in pages are served by
  the gateway itself, on a port of its choosing, so the phone may reach it while the hotspot runs; every
  other address on that network stays closed except the sign-in page's own. On a hotel's network that is
  the hotel's gateway. On a home network it would be the home router's admin page, but there the sign-in
  is never offered with Home Assistant connected, and needs a press and the password from the screen.
- **Address ranges.** The hotspot's subnet is picked so it can't overlap the network the Show is on, or
  the tailnet (100.64.0.0/10).
- **The Show doesn't handle sign-in data.** The portal page goes to the phone and the sign-in goes from
  the phone. Nothing is proxied or rewritten.
- **No logs of what the phone visits.** dnsmasq runs without query logging, leases stay in `/run`, and
  the daemon logs only "hotspot started/stopped/online" and the number of phones that joined.
- **Pinned packages.** `hostapd` and `dnsmasq` are in `packages-rootfs.txt` at Alpine's versions and
  updated with the image. dnsmasq binds to `ap0` only and runs only while the hotspot does. The hotspot
  serves only 2.4 GHz channels allowed on the world domain (1 to 11).
- **Unchanged.** The portal network itself stays untrusted, as it is today. Home Assistant traffic is
  protected by Tailscale and the API key.

## On a Dot (Echo Dot 3rd gen, Echo Input)

No screen, so everything is said, from clips recorded once with Piper (`tools/make-dot-prompts.py`, as
Improv's are; English only, as those are) and played on the Dot's own speaker: no Home Assistant is
there to speak for it on such a network.

- **Notice:** once per finding, "This Wi-Fi network wants you to sign in on a web page. To sign in with
  your phone, hold my action button for a second." Self-started, so it waits out quiet hours.
- **Start:** a hold (700 ms) of the action button, only while a sign-in is wanted and no hotspot runs.
  The hold is otherwise the second assistant's and the setup page's; on a network that wants a sign-in
  neither is any use (no Home Assistant), and a setup page open to a hotel's network is unwanted, so the
  sign-in takes it (`buttons.Claim`). The long hold (5 s, Bluetooth pairing) stays pairing's, and takes
  back a hotspot its own hold had just started.
- **Password:** 16 digits (about 53 bits), said one at a time in four groups of four. Digits sound
  alike in no voice the way b, d, e and v do. The name, `TECHO5-` and four hex digits of the MAC as on the
  Show, is spelled out.
- **While it runs:** a press says the name and password again, a hold stops it; every press of the
  action button is the sign-in's (no turn, no setup-page let-in, no radio). The ring pulses violet.
- **Stops:** said for online, the ten minutes, a stop and a failure; in quiet hours only within 30 s
  of a press.
- **Who hears the password:** only the Dot's own speaker. With a Bluetooth sink attached the codec
  gets silence and the speaker layer can't send one sound to it alone, so the Dot says "Turn off
  Bluetooth to hear the password." in its place; a sink that attaches mid-readout stops the speaker.
  During the readout the microphones hand on silence at the source (`privacy.Hush`, the same cut a
  software mute makes), so wake detection, kept clips, the pre-roll, the baby monitor and a call all
  get silence, and pick up again after.
- **Alarms:** while the hotspot runs, a press stops a ringing alarm or timer before it repeats anything.
- **The press:** decided from what the portal last published (atomics), never under the portal's lock;
  the work goes to a goroutine of its own.
- **Size:** the hotspot's clips (0.84 MB) are in the `dot` and `dot,donut` builds; the Dot 5th gen's
  (`dot,cannoli`) carries only the notice.
- **Image:** `hostapd` in techo5-dot's `packages-donut.txt` (Dot 3 and Input image only, about 1.15 MB
  installed) and `dnsmasq` in its `packages-hotspot.txt` (0.27 MB); `techo5-dns` (uid 90, in `inet`)
  made by its boot.sh. No `iw`: ap0 is there from the start, and the link's frequency comes from the
  supplicant.

### On an Echo Dot 2nd gen (and an Echo 2nd gen on 3.18)

- **Access point:** `echo S > /dev/wmtWifi`, once a boot, registers p2p0 beside wlan0 and leaves wlan0
  associated (Fire OS's way). The image's wpa_supplicant 2.11 runs p2p0 as the access point (`mode=2`,
  `ap_scan=2`) from a 0600 file in /run, its control socket in a 0700 folder; the password is never on
  its command line. No hostapd. Teardown stops it and takes the address off; p2p0 stays up and registered.
- **Kernel:** a Wi-Fi 6 phone joining panicked the stock driver (an element with no checker called
  through NULL). Patch 0050 fixes it and adds a read-only parameter that says so; without it, no hotspot.
- **The plan's AP:** the interface (ap0 or p2p0) and the program (hostapd or wpa_supplicant) are the
  plan's (`apWay`), so the firewall, dnsmasq and the teardown are the same code on both.
- **Image:** dnsmasq in techo5-dot's `packages-hotspot.txt` (Dot 2, Echo 2nd gen, Dot 3, Input), with
  `techo5-dns` made by both boot scripts; hostapd stays the Dot 3's.

## Where it goes in the code

- **`feature/portal` (new):**
  - detection (check URL, state)
  - the hotspot session: write a `hostapd` config in `/run`, start and stop `hostapd` and `dnsmasq` by
    pid
  - firewall chains `TECHO5-AP-IN` and `TECHO5-AP-FWD` with `iptables-legacy`, removed again on stop
  - the 10-minute and "online" stops
- **Display:**
  - the notice, the Wi-Fi page line, the sign-in sheet with the QR code and password (see
    `render_wifi.go`)
  - the translations for the new strings
- **boot.sh watchdog:** the session holds `/run/techo5/wifi-setup` only while the Show re-joins.
  - The daemon already writes and removes it (`lib/wifi.SetupFlag`).
  - Check that holding it for up to 10 minutes doesn't fight the screen's own use of it.
- **`tools/linux/packages-rootfs.txt`:** add `hostapd` and `dnsmasq`. This is about 1.6 MB in the
  image.
- **Docs:**
  - `docs/setup.md` "School, college or work Wi-Fi": replace "aren't supported" with the new flow
  - which devices can do it
  - the security notes above, short

## Flash writes and size

The hotspot and leases live in `/run`, and the session writes nothing to `/data`, so it adds no flash
writes against the 35 MB/day baseline. The image grows by about 1.6 MB.

## Testing

- **Bench:** a fake portal on a second Show, as used on 2026-11-29.
  - It runs an open `ap0` network with dnsmasq, DNATs port 80 to a small page with an Accept button,
    and lets a MAC through on Accept.
  - The fake portal must send `Connection: close`, or a browser keeps reusing the connection it opened
    before signing in.
- **Unit tests:** detection (204, redirect, 200 with a page, timeout), the session's stop rules, and
  that the firewall rules contain no `tailscale0`/`netbird0` forward and are removed on stop.
- **Device checks:**
  - from a phone on the hotspot: 8181, 22, 6053 and the add-on ports don't answer
  - the tailnet's 100.x addresses don't answer
  - the portal and the internet do
- **A real hotel or guest network** before release, if one is at hand.
- **Run `iw list`** on the Spot, the Show 8 2nd gen and the Skylight to fill in the device table.

## Follow-up, after the portal sign-in ships: setting a Show up from a phone

This uses the same short-lived hotspot for another job: getting a Show onto a network with a phone,
instead of typing a long Wi-Fi password on its screen. It helps:
- on a new network, or after a router or password change
- when setting a Show up for someone else (the `--for-someone-else` installs)

`docs/standalone-plan.md` lists it as option 3. This plan's hotspot code is the moving part it was
waiting for.

How it works for the user:

1. On the Show's Wi-Fi page, **Set up from your phone** starts the hotspot and shows its name, a fresh
   password and a QR code. It's the same press-on-the-screen start as the sign-in, never remote.
2. The phone joins and opens the setup page at the hotspot address (a second QR code, or a page that
   opens by itself).
   - The setup page asks to be let in, as it does today.
   - The Show's screen shows the tap that lets the phone in, so only someone at the Show gets in.
3. The phone picks the network and types the password on the setup page's Wi-Fi section. That includes
   the school/work (802.1X) form, which is much easier on a phone than on the Show.
4. The Show joins the network and stops the hotspot. The phone goes back to its own Wi-Fi.
   - If the new network has a sign-in page, the Show goes straight on to the portal flow above, with
     the phone already joined.

How it differs from the sign-in hotspot:

- **No routing:** forwarding stays off. The phone reaches only the Show.
- **One more port:** `ap0` INPUT allows DHCP, DNS and the setup page's port (8181), and nothing else.
  Everything else stays closed: SSH, 6053, AirPlay, Sendspin, the camera and the add-on ports.
- **The setup page's own let-in still applies.** Joining the hotspot alone gets the phone nothing but
  the "asking to be let in" page.
- **Same 10-minute limit,** Cancel, and stop on success. It works with no saved network at all, which
  is the case it is most for. The watchdog's "no network saved" branch already leaves the supplicant
  alone.

Same devices as the sign-in hotspot (those with `ap0`). The Dots keep Improv over Bluetooth, which
already does this job for them.

## Open questions

1. The network name: `TECHO5-<room>` is friendly, but it puts the room name on the air for 10 minutes.
   `TECHO5-xxxx` from the MAC would avoid that.
2. Should the Show also redo detection when a portal session expires (many hotels log you out after 24
   hours), and show the notice again? Probably yes: same flow.
3. Could a Show on Amazon's older Show 8 1st gen kernel need a different `ap0` bring-up? Check on one.
