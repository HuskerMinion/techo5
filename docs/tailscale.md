# Tailscale: reaching a device from away

Got a device in another house, like a relative's or a vacation home? With [Tailscale](https://tailscale.com)
it can stay in your own Home Assistant. You add it once by its name on your Tailscale network (your
*tailnet*). After that it works wherever it's plugged in, and nobody has to open ports on a router.

Every Echo Show, Echo Spot and Skylight image has Tailscale in it. It's off until you give it a key.

| Your setup | What to know |
| --- | --- |
| Echo Show 8 2nd gen on Amazon's kernel | Tailscale isn't offered. It needs the 64-bit kernel. |
| Echo Dot | It doesn't have Tailscale. Dots stay in the house. |
| Your own [Headscale](https://headscale.net) server | The device can join that instead. See [Your own Headscale](#your-own-headscale). |
| NetBird | It's an add-on now. See [NetBird](netbird.md). |

## Set it up

Do this while the device is still at home, where you can stand at it.

1. **Add the device to Home Assistant at home first.** Until the device has an encryption key, it refuses Home Assistant over the tailnet. Otherwise, anyone on your tailnet could add it first. Home Assistant may call this an invalid key. The device also won't turn Tailscale on without a key.

   | Your case | What to do |
   | --- | --- |
   | It's in your Home Assistant with a key | Go on to step 2. |
   | You have its key, but Home Assistant isn't on the same network | Go on, and type that key in step 4. The installer keeps it in `backups/<serial>/home-assistant.key`. |
   | You don't have its key | On the setup page, go to **Network** and choose **Let a Home Assistant add this device**. Within 15 minutes, add it by its home address and leave the key empty. |

   Don't open that window if you already have a key that works. It removes the key, and a Home Assistant that has the device loses it.
2. **Make an auth key.** First add the tag `tag:techo5` to your [access rules](#access-rules). Then, in the
   Tailscale admin console, go to **Settings → Keys → Generate auth key**. Make the key **pre-approved** and
   **single-use**, with a short expiry, and give it the tag **`tag:techo5`**. A tagged device doesn't
   expire. It stays on your tailnet until you remove it in the admin console.
3. **Give the device the key.** You can do it either way:
   - On the setup page, go to **Network → Tailscale**, paste the key and choose **Join**. The page is plain
     HTTP on your home network, so a single-use key is the safe choice.
   - In Home Assistant, use the [`tailscale_login` action](actions.md#join-a-tailnet).

   The device uses the key once and doesn't keep it. The **Tailscale status** sensor then says
   *Connected as kitchen (100.x.y.z)*. The screen says it's connected too, under **Settings → Connections**.
4. **Add the device to Home Assistant by its tailnet name.** The Home Assistant host has to be on the
   tailnet too, with Tailscale on the host or Tailscale's Home Assistant add-on. Go to **Settings →
   Devices & services → ESPHome** and add the device by its tailnet name (`kitchen`, or
   `kitchen.your-tailnet.ts.net`) with the same encryption key. Then remove the old entry that used its home
   address.
5. **Give the device a Home Assistant address that works from away.** The device fetches photos,
   wallpapers, weather forecasts, calendars and Home Assistant cameras itself. A home address like
   `http://192.168.x.y:8123` or `http://homeassistant.local:8123` won't work once it's away.
   Use Home Assistant's tailnet address or name instead: `http://100.x.y.z:8123` or
   `http://homeassistant.your-tailnet.ts.net:8123`. Set it with **Connect to Home Assistant** on the setup
   page or the [`home_assistant` action](actions.md#connect-the-device-to-home-assistant). In your
   [access rules](#access-rules), let `tag:techo5` reach `tag:homeassistant` on `tcp:8123`.
6. **Take it where it goes.** Set up the Wi-Fi there on the device's own Wi-Fi page. That's all anyone
   there has to do. It rejoins the tailnet by itself.

The **Tailscale** switch turns it off and on again, in Home Assistant and on the screen. While it's off,
the device keeps its place on the tailnet.

## What it does, and what it doesn't

Entities, actions and voice through your Assist pipeline work as they do at home. The device's firewall
lets the tailnet reach three ports and ping, and nothing else:

| Port | What it's for | When it answers |
| --- | --- | --- |
| 6053 | Home Assistant, over the encrypted ESPHome connection | Once the device has an encryption key |
| 8181 | The setup page | Only with [Remote setup](#remote-setup) or [Setup page over VPN only](#setup-page-over-vpn-only) |
| 22 | SSH, with the keys you gave it (`ssh_keys`) | Only if you turned SSH on |

- **These stay in each house:** announcements, Drop In, calls between devices, shared settings, AirPlay,
  Spotify Connect, the Music Assistant player and the camera stream. A device from away never counts as one of
  this house's devices, even on the same tailnet.
- **The device takes nothing from the tailnet.** It uses no DNS, routes or exit node from it, and has no
  Tailscale SSH or Taildrop. Those parts are left out of the build.
- **What Tailscale sees:** the device sends it no logs. Like any Tailscale device, it does tell Tailscale's
  coordination server its name and network addresses, so its name shows in your admin console.

## Your own Headscale

[Headscale](https://headscale.net) is a control server you run yourself in place of Tailscale's. The
device runs the same Tailscale client, and everything else on this page still holds. These parts differ:

1. **Keep Headscale's default address ranges.** They're `prefixes` in its `config.yaml`: `100.64.0.0/10` and
   `fd7a:115c:a1e0::/48`. The device uses them to tell a request from away from one in the house. With
   other ranges it turns Tailscale off, and its log says why.
2. **Make a pre-auth key** on the Headscale server, single-use with a short expiry:

   ```sh
   headscale preauthkeys create --user <user> --expiration 1h
   ```

   Keys from Headscale 0.28 and later start with `hskey-auth-`. Older ones are a long run of letters and
   digits. Both work.
3. **Give the device the key and the server's address.** You can do it either way:
   - On the setup page, go to **Network → Tailscale** and paste the key. Type the server's address
     (`https://headscale.example.com`) in **Headscale server** and choose **Join**.
   - In Home Assistant, use the [`headscale_login` action](actions.md#join-a-headscale-tailnet).

   A device that was on Tailscale's own tailnet leaves it and joins yours as a new device. To move it back,
   join again with **Headscale server** left empty.
4. **Put the access rules in Headscale's own policy file.** Write the same limits as under
   [Access rules](#access-rules): only Home Assistant reaches port 6053, and only your own devices reach
   8181 and 22.

The **Tailscale status** sensor and the screen read the same as with Tailscale's server. The setup page
also names the Headscale the device is on.

Does your Headscale use a certificate from your own certificate authority? Save that authority on the setup
page before you join, since saving it restarts the device's software. See
[A certificate authority of your own](setup.md#a-certificate-authority-of-your-own).

## Remote setup

At home, the setup page needs a press on the device, or **Let in from Home Assistant**
([setup.md](setup.md#the-setup-page)). For a device in another home, do this:

1. Turn on **Remote setup** in Home Assistant. It opens the setup page and lets the tailnet reach it, just for
   this opening. It needs an API encryption key.
2. Open `http://<the device's tailnet address>:8181/setup` in a browser on the tailnet. Use the address
   (`100.x.y.z`). The page refuses the name.
3. The page asks to be let in. **Setup page asking** in Home Assistant says where the browser is. If that's
   yours, press **Let in from Home Assistant**. The device's screen says a browser was let in, so whoever is
   in the room knows.
4. When you're done, turn **Remote setup** off or close the page. Every browser it let in is let go. The next
   time the page opens, only the house can reach it again.

<a id="setup-page-over-the-tailnet-only"></a>

## Setup page over VPN only

The setup page is plain HTTP, so what you type there crosses the home Wi-Fi in clear text. That includes
the Wi-Fi and SIP passwords and the session cookie. If the device is on a VPN, you can keep the page off the
home network. It works with Tailscale and with the NetBird add-on.

Turn on **Setup page over VPN only**. It's in Home Assistant, on the setup page's **Network** tab, and on the
device's own settings screen under **Privacy**. It's off by default.

While it's on:

- Open the page from Home Assistant's **Setup page** switch or the device's settings screen, as usual. You don't
  need **Remote setup**.
- Browse to the VPN address on the device's screen, `http://100.x.y.z:8181/setup`. The name doesn't work.
- Let the browser in with a press on the device, or with **Let in from Home Assistant**, which needs the API
  encryption key.
- On the home network, `/setup` and everything under it answers **404**. Announcements and calls between
  devices, the camera and the screenshot page work as before.

### It can't lock you out

| What happens | What the device does |
| --- | --- |
| No VPN: first setup, the VPN is down, Tailscale is off, or the NetBird add-on is removed | The page opens on the home network, as if the switch were off. |
| The VPN drops while the page is open | The page goes back to the home network at once. |
| You want to turn the switch off | Use Home Assistant, the **Network** tab over the VPN, or the device's settings screen. The screen needs neither the VPN nor the page. |
| The device has no screen | Use the switch in Home Assistant, or the setup page over the VPN. |

Turning it off closes the VPN's way to the page, unless **Remote setup** is on. It also lets go of the browsers
it let in over the VPN.

The setting belongs to the device. It's never in an exported settings file, and restoring a file doesn't change
it. Dots have no Tailscale, so they have no such switch.

### How the device tells the VPN from the home network

You don't need this to use the switch. It's here if you want to check how it works.

- **It goes by the device's own address.** A request came over the VPN if it reached one of the device's own VPN
  addresses, in `100.64.0.0/10` or `fd7a:115c:a1e0::/48`. The sender's address and headers don't count. A
  request that reaches a home address is the home network, even through a VPN subnet route.
- **Requests from the device itself** (loopback) are let through, unless they carry `X-Forwarded-For`,
  `X-Real-IP` or `Forwarded`. Those came through a proxy, so they count as the home network and are refused.
- **It needs a VPN interface.** Tailscale starts with `--tun=tailscale0`, and the NetBird add-on uses `netbird0`.
  In Tailscale's userspace networking mode there's no interface, so the page would stay on the home network.
  TECHO5 doesn't start it that way.

### Packets for the VPN address from the home network

Linux accepts a packet for any of its own addresses on any interface. So a computer on the same Wi-Fi could send
packets to the device's VPN address and pass for the VPN. A firewall guard stops that.

- **What it drops:** packets for the device's own VPN addresses that didn't come in on a VPN interface
  (`tailscale*`, `netbird*`) or from the device itself (`lo`).
- **What it leaves alone:** everything else. It matches only the device's own VPN addresses, never the whole
  `100.64.0.0/10` range, so a home network numbered in that range isn't touched.
- **Where it is:** a chain called `TECHO5-TSGUARD`, for IPv4 and IPv6, kept as the first rule of INPUT. The
  device looks each minute and puts it back if something moved it. It's updated when the addresses change and
  removed with the VPN.
- **Until it's in:** it goes in within a minute of the VPN coming up. Until then, or if the firewall can't be
  changed, the page opens on the home network as it does with no VPN. The setup page's HTTPS card doesn't take a
  key over the VPN either. A guard that couldn't be built in full isn't kept, and the device tries again.

As far as we know, Tailscale's own firewall rule covers a different case: packets *from* tailnet addresses that
don't come in on its interface. We haven't checked that on a device.

## Access rules

Without rules of your own, every device on your tailnet can reach those three ports. With the rules below, only
your Home Assistant host reaches the ESPHome connection, and only your tailnet admins' devices reach the setup
page and SSH.

1. Tag the Home Assistant host `tag:homeassistant`.
2. Take out the rule that lets everything reach everything. A new tailnet's policy starts with it, and these rules
   add nothing while it's there.
3. Add these, and change them to suit you:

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

- **Don't turn Tailscale off from far away.** It cuts your only way to the device. Somebody there then has to turn
  it back on with the switch on the screen.
- **Voice from away goes through your Home Assistant.** If your internet or Home Assistant is down, the device
  can't answer. Its clock, alarms and timers keep working.
- **If a device goes missing,** remove it in the admin console under **Machines**. Until you do, it stays on your
  tailnet.
- **It takes about 13 MB** in every Show, Spot and Skylight image, used or not. It uses some memory while it
  runs. When it's off, nothing runs.
- **A diagnostics bundle leaves out** the device's tailnet name and address, and your Headscale's address.
- **We build Tailscale from its own source** with
  [tools/linux/build-tailscaled.sh](../tools/linux/build-tailscaled.sh), pinned to a tested version. Its license
  (BSD-3-Clause) is in the image at `/usr/share/licenses/tailscale/LICENSE`.
