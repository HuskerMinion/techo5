# Tailscale: reaching a device from away

A TECHO5 device can join your [Tailscale](https://tailscale.com) network (your *tailnet*). That lets
a device in another house, a relative's or a vacation home, stay in your own Home Assistant: added
once by its tailnet name, it keeps working wherever it is plugged in, with no ports opened on
anybody's router.

Every Echo Show, Echo Spot and Skylight image carries Tailscale, off until you give it a key. If you run
your own [Headscale](https://headscale.net) server, the device can join that instead: see
[Your own Headscale](#your-own-headscale). If you use NetBird, see [NetBird](netbird.md): it is an add-on now. Tailscale needs
the device's 64-bit kernel: an Echo Show 8 2nd gen still on Amazon's kernel doesn't offer it. The Echo
Dots don't carry it: they stay in the house.

## What it does, and what it doesn't

- **Home Assistant over the tailnet.** Home Assistant reaches the device on its usual encrypted
  ESPHome connection (port 6053), by the device's tailnet name. Everything works as it does at home:
  the entities, the actions, voice through your Assist pipeline.
- **The setup page, only when you open it from Home Assistant.** Over the tailnet, the device's web
  port answers nothing: no camera, no screen, no announcements or calls between devices, no shared
  settings. The one exception is **Remote setup** (below), for as long as you turn it on, or **Setup page over VPN only** (below) when you chose it.
- **SSH, if you turned it on.** The device's SSH server answers on the tailnet too, with the keys you
  gave it (`ssh_keys`) and nothing else. It is off unless you turn it on.
- **Nothing else gets in.** The device's firewall lets the tailnet reach only those three ports (6053,
  8181 and 22) and ping. AirPlay, Spotify Connect, the Music Assistant player and the camera stream
  answer only the house the device is in.
- **The device takes nothing from the tailnet.** No DNS, routes or exit node; no Tailscale SSH or
  Taildrop; and it sends Tailscale no logs. Those parts are left out of the build. Like any Tailscale
  device, it does tell Tailscale's coordination server its name and its network addresses, so its
  name shows in your admin console.
- **Announcements, Drop In and shared settings stay in each house.** A device from away is never
  one of this house's devices, even on the same tailnet.

## Set it up

Do this while the device is still at home, where you can stand at it.

1. **Add the device to Home Assistant at home first.** Until the device has an encryption key, it refuses Home Assistant over the tailnet. Otherwise, anyone on your tailnet could add it first. Home Assistant may call this an invalid key. The device also won't turn Tailscale on without a key.

   | Your case | What to do |
   | --- | --- |
   | It's in your Home Assistant with a key | Go on to step 2. |
   | You have its key, but Home Assistant isn't on the same network | Go on, and type that key in step 4. The installer keeps it in `backups/<serial>/home-assistant.key`. |
   | You don't have its key | On the setup page, go to **Network** and choose **Let a Home Assistant add this device**. Within 15 minutes, add it by its home address and leave the key empty. |

   Don't open that window if you already have a key that works. It removes the key, and a Home Assistant that has the device loses it.
2. **Make an auth key.** In the Tailscale admin console, **Settings → Keys → Generate auth key**.
   Make it **pre-approved**, **single-use**, with a short expiry, and give it the tag **`tag:techo5`**
   (add the tag to your access rules first, below). A tagged device doesn't expire off the tailnet, so
   it stays on until you remove it in the admin console.
3. **Give the device the key.** Either:
   - the setup page: **Network → Tailscale**, paste the key, **Join**. The setup page is plain
     HTTP on your home network, which is one more reason for a single-use key; or
   - Home Assistant: the [`tailscale_login` action](actions.md#join-a-tailnet).

   The key is used once, to join, and isn't kept. The device's **Tailscale status** sensor then says
   *Connected as kitchen (100.x.y.z)*, and the screen says it's connected under **Settings →
   Connections**.
4. **Add the device to Home Assistant by its tailnet name.** The Home Assistant host has to be on
   the tailnet too: Tailscale on the host, or Tailscale's Home Assistant add-on. In **Settings →
   Devices & services → ESPHome**, add the device with its tailnet name (`kitchen`, or
   `kitchen.your-tailnet.ts.net`) and the same encryption key. Remove the old entry that used its
   home address.
5. **Point the device's own Home Assistant address at the tailnet too.** Step 4 lets Home Assistant
   reach the device (port 6053: entities, actions, voice and camera), while features the device
   fetches from Home Assistant itself (photos, wallpapers, weather forecasts, calendars and Home
   Assistant cameras) go the other way, using the Home Assistant URL stored on the device. If that
   URL is still a home LAN address (`http://192.168.x.y:8123` or `http://homeassistant.local:8123`),
   it won't resolve once the device is away. Set it to Home Assistant's tailnet address or MagicDNS
   name (`http://100.x.y.z:8123` or `http://homeassistant.your-tailnet.ts.net:8123`) using
   **Connect to Home Assistant** on the setup page or the [`home_assistant` action](actions.md#connect-the-device-to-home-assistant), and
   allow `tag:techo5` to reach `tag:homeassistant` on `tcp:8123` in your [access rules](#access-rules).
6. **Take it where it goes,** and set up the Wi-Fi there on the device's own Wi-Fi page. That's all
   anyone there has to do: it rejoins the tailnet by itself.

The **Tailscale** switch, in Home Assistant and on the screen, stops it and starts it again; stopped,
the device keeps its place on the tailnet and rejoins when turned back on.

## Your own Headscale

[Headscale](https://headscale.net) is a control server you run yourself in place of Tailscale's. The
device runs the same Tailscale client either way; only where it joins changes. Everything above holds,
with these differences:

1. **Keep Headscale's default address ranges** (`prefixes` in its `config.yaml`: `100.64.0.0/10` and
   `fd7a:115c:a1e0::/48`). The device goes by those ranges to tell a request from away from one in the
   house. On a Headscale numbered anywhere else it won't stay connected: it turns Tailscale off, and
   its log says why.
2. **Make a pre-auth key** on the Headscale server, single-use with a short expiry:

   ```sh
   headscale preauthkeys create --user <user> --expiration 1h
   ```

   Keys from Headscale 0.28 and later start `hskey-auth-`; older ones are a long run of letters and
   digits. Both work.
3. **Give the device the key and the server's address.** Either:
   - the setup page: **Network → Tailscale**, paste the key, type the server's address
     (`https://headscale.example.com`) in **Headscale server**, **Join**; or
   - Home Assistant: the [`headscale_login` action](actions.md#join-a-headscale-tailnet).

   A device that was on Tailscale's tailnet leaves it and joins the Headscale like a new device. Joining
   again with **Headscale server** left empty moves it back to Tailscale's.
4. **Access rules** go in Headscale's own policy file. Write the same limits as under
   [Access rules](#access-rules): only Home Assistant reaches port 6053, and only your own devices
   reach 8181 and 22.

The **Tailscale status** sensor and the screen read the same as with Tailscale's server. The setup
page also names the Headscale the device is on.

A Headscale with a certificate from a certificate authority of your own can be joined once that
authority is saved on the setup page: see
[A certificate authority of your own](setup.md#a-certificate-authority-of-your-own). Save it before
joining, since saving it restarts the device's software.

## Remote setup

The setup page normally needs a press on the device, or **Let in from Home Assistant** for a browser on
the device's home network ([setup.md](setup.md#the-setup-page)). For a device in another home:

1. Turn on **Remote setup** in Home Assistant. It opens the setup page and lets the tailnet reach it,
   for this opening of the page only. It needs an API encryption key.
2. Open `http://<the device's tailnet address>:8181/setup` in a browser on the tailnet. Use the
   address (`100.x.y.z`), not the name: the page refuses a request by name from the tailnet.
3. The page asks to be let in. **Setup page asking** in Home Assistant says where the browser is
   asking from. If that's yours, press **Let in from Home Assistant**. The device's screen says a
   browser was let in, so whoever is in the room knows.
4. When you're done, turn **Remote setup** off, or just close the page. Either way every browser it
   let in is let go, and the next time the page opens it's the house's own again.

<a id="setup-page-over-the-tailnet-only"></a>

## Setup page over VPN only

The setup page is plain HTTP on the device's home network, so what you type there (the Wi-Fi and SIP
passwords, the session cookie) crosses the Wi-Fi in clear text while it is open. On a device that is on a
VPN (Tailscale, or NetBird through the add-on) you can keep the page off the home network entirely.
The switch is **Setup page over VPN only**: in Home Assistant, on the setup page's **Network**
tab, and on the device's own settings screen (**Privacy**). It is off by default; off, nothing changes.

While it is on, every time the setup page opens (the **Setup page** switch in Home Assistant, or from the
device's settings screen) it opens the way Remote setup does, with no **Remote setup** switch needed:

- It is reachable from the VPN at the device's VPN address, `http://100.x.y.z:8181/setup` (not by
  name, as above), with the same **Let in** step: a press on the device, or **Let in from Home
  Assistant** (which needs the API encryption key). The device's screen shows the VPN address to
  open.
- The setup page's own paths (`/setup` and everything under it) answer **404** to the home network. The
  rest of the port keeps answering the home network as before: announcements and calls between devices,
  the camera and the screenshot page are not affected.
- Which way a request came is decided by the connection: the address of the device it reached must be
  one of the device's own on the VPN (IPv4 `100.64.0.0/10` and IPv6 `fd7a:115c:a1e0::/48` alike),
  whatever its source address or headers say. A request from the device itself (loopback) is let
  through, unless it carries `X-Forwarded-For`, `X-Real-IP` or `Forwarded`: a local reverse proxy
  forwarding the home network to the device's loopback would otherwise count as the device itself, so a
  forwarded request is treated as the home network and refused. Something on the home network that reaches a home address of the device, even through a
  VPN subnet route, is the home network.
- The device's VPN address counts as the VPN only while the device's own firewall guard is in:
  rules (chain `TECHO5-TSGUARD`, IPv4 and IPv6) that drop packets sent to that address unless they came
  in over the VPN, so a computer on the Wi-Fi can't pass for the VPN by sending to it. The guard
  goes in within a minute of the VPN coming up; until it is in, or if the firewall can't be changed,
  the page opens on the home network as it does with no VPN, and the setup page's HTTPS card doesn't
  take a key over the VPN.

It can never lock you out:

- It counts only while the device is connected to its VPN and has an address of its own on it. With
  no VPN (first setup, the VPN is down, Tailscale is off, the NetBird add-on is removed) the
  setting has no effect and the page opens on the home network as it always did. The same holds if
  Tailscale runs without a network interface of its own (userspace networking): the page stays on the
  home network.
- If the VPN drops while the page is open, the setting stops counting at once and the page falls back
  to the home network (no lockout, by design).
- On a device without a screen, the way back from the home network while the switch is on is the Home
  Assistant switch (or the setup page over the VPN).
- Which addresses count as the device's own: its Tailscale starts with a kernel interface
  (`--tun=tailscale0`), and NetBird's add-on uses `netbird0`, so both have addresses to find. In
  Tailscale's userspace-networking mode there would be no interface and no address, so the setting would do
  nothing there (the page stays on the home network); TECHO5 does not start it that way.
- It can be turned off from Home Assistant, from the **Network** tab (open over the VPN while it is
  on) and from the device's own settings screen, which needs neither the VPN nor the page.
- Turning it off closes the VPN's way to the page, unless **Remote setup** is on, and lets go of the
  browsers it let in over the VPN.

The setting belongs to the device: it is never in an exported settings file, and restoring a file
neither turns it on nor off. On a Dot, which has no Tailscale, there is no such switch.

### Packets for the VPN address from the home network

Linux accepts a packet addressed to any of its own addresses on any interface. So a host on the same
Wi-Fi could send packets for this device's VPN address to its Wi-Fi interface, and the device would
see a connection that reached a VPN address. While a VPN is up, the daemon has its firewall drop
what is addressed to the device's own VPN addresses and did not arrive on a VPN interface
(`tailscale*`, `netbird*`) or on the device itself (`lo`). It is a chain of its own,
`TECHO5-TSGUARD`, for IPv4 and IPv6, made when the daemon starts and when the addresses change, and
removed with the VPN. It is kept the first rule of INPUT: the daemon looks each minute (the other
firewall doors insert at the top too) and puts it back, and a guard that could not be built in full is
not kept, and is tried again. Only the device's own VPN addresses are matched, never the whole
100.64.0.0/10 range, so a home numbered in that range is not touched; Tailscale's and NetBird's own
traffic arrives on their interfaces and passes. A device with no VPN interface (userspace
networking) has no such rules. Tailscale's own firewall rule, as far as we know, matches tailnet-range *sources* that do not come in
on its interface, which is a different packet; this has not been checked on a device.

## Access rules

Without rules of your own, every device on your tailnet can reach those three ports. These rules let
only your Home Assistant host reach the ESPHome connection, and only the devices of your tailnet's
admins reach the setup page and SSH. Tag the Home Assistant host `tag:homeassistant`. A new tailnet's
policy starts with a rule that lets everything reach everything: take that rule out, or these add
nothing. Then adjust to taste:

```json
{
  "tagOwners": {
    "tag:techo5":        ["autogroup:admin"],
    "tag:homeassistant": ["autogroup:admin"]
  },
  "grants": [
    {"src": ["tag:homeassistant"], "dst": ["tag:techo5"],        "ip": ["tcp:6053"]},
    {"src": ["tag:techo5"],        "dst": ["tag:homeassistant"], "ip": ["tcp:8123"]},
    {"src": ["autogroup:admin"],   "dst": ["tag:techo5"],        "ip": ["tcp:8181", "tcp:22"]}
  ]
}
```

## Good to know

- **Cost on the device:** about 13 MB in every Show, Spot and Skylight image, used or not, and some
  memory while it runs. Off, nothing runs.
- **Voice from away goes through your Home Assistant,** so if your internet or Home Assistant is down,
  the device far away can't answer. Its clock, alarms and timers keep working.
- **A diagnostics bundle leaves out** the device's tailnet name and address, and your Headscale's
  address.
- **Turning Tailscale off** in Home Assistant from far away cuts your only way to it. Turning it back
  on then needs somebody there: the switch on the screen.
- **A device that goes missing** stays on your tailnet until you remove it in the admin console's
  **Machines**. Remove it there, and it's off for good.
- Tailscale is built from its own source by
  [tools/linux/build-tailscaled.sh](../tools/linux/build-tailscaled.sh), pinned to a tested version.
  Its license (BSD-3-Clause) is in the image at `/usr/share/licenses/tailscale/LICENSE`.
