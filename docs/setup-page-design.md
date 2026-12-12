# The setup page: a design to argue with

Built since; the user guide is [The setup page](setup.md#the-setup-page). Where it differs from this
design, setup.md is right: Home Assistant can let a browser in, the page installs add-ons from the signed
catalog, and of "Still to build" only the SIP account is still missing. This is the write-up asked for before any code, because this is the first
thing on a TECHO5 device that **accepts input** rather than serving pictures, and the first that a
browser on the network can change the device with.

What it is for: the handful of settings that are miserable or impossible to set on the device itself
— a radio station's stream URL, a SIP password, the time zone on a device with no screen. On a Show
or a Spot it saves typing. **On a Dot it is the only interface there is.**

## What has to move first

The web server today lives inside `feature/camera` and starts only when `camera.Available()` is
true. On a Dot that is `false`, so **a Dot runs no web server at all**. The server has to come out
into a feature of its own that runs everywhere, with each path gated by its own switch:

| Path | Gate | Today |
|---|---|---|
| `/camera.jpg`, `/camera.mjpeg` | Camera web access | in `feature/camera` |
| `/screen.png` | Screen web access, and its key or this page's session | in `feature/camera` |
| `/setup` and its posts | Setup page, new | — |

One port (8181), three gates, none of them on by default, and the port closed when all three are off.
That is how it behaves now and it should keep behaving that way.

## Getting in: a press on the device

No password, no code to read off a screen a Dot does not have. The page asks you to **press the
button on the device**, and the press is what authorizes the browser.

1. A browser asks for `/setup`. Nothing is readable yet: the page says *press the action button on
   your Kitchen device*, and waits.
2. The device says so too — a line on the screen where there is one, the light ring pulsing where
   there is not — so that a page asking for a press cannot be mistaken for something else. **Anybody
   in the room can see that a browser is asking.** That is the point of it.
3. A press within sixty seconds issues a session cookie to *that* browser. No press, no session, and
   the page says so and offers to ask again.
4. The session lasts while setup mode is on and dies with it, with the daemon, or after an hour.

Why a press rather than a code: it proves the same thing — someone is standing at the device — and it
works on every device, including the one with no display. It also cannot be shoulder-surfed or read
off a photograph.

Rules that go with it:

- **One press, one session.** A press authorizes the browser that was waiting, not every browser that
  happens to be asking. If two are waiting, the press is refused and both are told why: ask again,
  one at a time.
- **A press is not a login.** It cannot be replayed: the pending request has a nonce, it expires with
  the sixty seconds, and it is forgotten once used.
- **Setup mode is off by default**, turned on from the device's own screen (Settings → Privacy), from
  Home Assistant, and — on a Dot — by holding the action button, since there is nowhere else to ask.
  The Home Assistant switch is deliberate: a Dot across the house is otherwise a walk. An automation
  can therefore open the page, but not get into it, because the press still gates entry.
- **It turns itself off** seven minutes after the last request — typing counts, so a page being used
  stays open — and in any case an hour after it was switched on.

## What it may write, and what it may never touch

Allowed:

- Radio favorites: a name and a stream URL, a handful of them, reorderable.
- The time zone.
- The device's name.
- The SIP account and the contact list — the reason the page is worth building at all, since a SIP
  password on a five-inch screen is the worst typing in this project.
- Wi-Fi, eventually, though provisioning over Bluetooth is the better answer for a device that has no
  network yet (this page needs one to be reachable).

Never, whatever the request says:

- **SSH keys.** They arrive from Home Assistant and nowhere else. Unchanged.
- **The Home Assistant encryption key.**
- **Anything that runs a command**, uploads a file that gets executed, or writes outside the settings
  the page lists.
- **Firmware.** Updates keep coming from signed releases, checked against the manifest, as they do
  now. A web page on the LAN must never be a way to put code on the device.

Every write is logged as what changed, never with a secret's value.

## What it may hear

The page never listens on its own. Recording takes of a word, for training a wake word, is the one
thing on it that uses the microphones, and only:

- **While Record takes of a word is switched on.** Only the device's screen or Home Assistant can
  switch it; the page shows it and the Remote API reads it, and it is off on a new device.
- **After a press on the device, for each recording.** The page asks; the action button, or Start on
  the screen behind the settings lock, starts it, as letting a browser in is done.
- **For two minutes at most**, with a chime at the start and the end, and the screen, or a Dot's ring,
  saying so for as long as it runs.

The takes stay in memory, for the browser that asked for them, until they are thrown away, recorded
over, or the page closes. Nothing is written to the device's storage and nothing is sent anywhere by the
device: the browser downloads them, over plain HTTP on your own network. The log says what was
recorded and why it ended, never the word typed.

## The shape of it

- **One page, served from the binary.** No framework, no fonts or scripts fetched from the internet,
  nothing that stops working when the device has no route out. The whole thing should be a few
  kilobytes of HTML.
- **Forms that post and reload.** It should work in a browser with JavaScript turned off. Polling for
  the press is the one place a little script earns its keep, with a "I pressed it" button as the
  fallback.
- **Plain HTTP on the LAN, HTTPS if you opt in (#976).** A device with no name has nothing to put a
  certificate on, and a self-signed one teaches people to click through warnings, so plain HTTP stays
  the default and nothing changes for a device without a certificate. Anybody who can see your network
  traffic can see what you type on a plain-HTTP page, including a SIP password. A device that does have
  a name and a certificate (Let's Encrypt over DNS-01, or your own authority) can serve the page over
  TLS: set a certificate and key on the Network tab (**Setup page over HTTPS**) or with the Home
  Assistant action `setup_https_certificate` (so a script can renew it every 60-90 days). They are
  checked before use: the key is the certificate's, the chain is in order, the certificate is for
  serving, names a host, and is valid now. Then the same pages are served on port 8443 (TLS 1.2 and
  up, Go's defaults) and a plain-HTTP request for a `/setup` path is answered with a 307 to the same host over
  `https://<host>:8443/...`, but only when the host the browser asked for is covered by the certificate
  (an exact name, an address among its names, or a wildcard match); asked for by an address or a name
  the certificate does not cover, the page is served over plain HTTP as before, so nothing is ever
  sent to a name that may not resolve on the network. It is never a 301 or 308, which browsers cache
  past an expiry. Every other path on 8181 (`/announce`, the cameras,
  `/screen.png`, ONVIF, DLNA) stays plain HTTP: other devices, Home Assistant and add-ons address them
  as `http://<device>:8181/...` and cannot follow a redirect to a certificate of the owner's own. So
  this protects what is typed on the page, not the other paths. A request over the tailnet is never
  redirected (that link is encrypted). No lockout: an expired, not-yet-valid, removed, unreadable or
  switched-off certificate means plain HTTP again at the next request, with a log line, and the state
  is the sensor **Setup page HTTPS state** and the card. The switch **Setup page HTTPS** turns it off
  (certificate kept) from Home Assistant at any time. The key is kept 0600 in `web-tls/pair.pem`
  beside the other secrets (written to a temporary file and renamed, so a renewal replaces certificate
  and key together), is never logged, shown or returned, is removed by a reset, and the action is
  refused while the Home Assistant link has no encryption key of its own. The page takes a private key only when the request arrived over TLS, by one of the device's own
  tailnet addresses (the address the connection reached, never a header or the source), or from the
  device itself; over plain HTTP from the home network the save form is replaced by a line saying where
  to paste it, and a post that still arrives that way is refused unread and logged. The first
  certificate is therefore set by the Home Assistant action or over the tailnet. 8443 serves the same pages as 8181, with the same switches and gates (announcements and the camera
  views included), not only the setup page; only the setup paths are redirected. The daemon opens
  8443/tcp on Wi-Fi in its own firewall chain only while the TLS listener is up and removes it with the
  listener, so it works on the Dots and without a new image. The certificate file is parsed again only
  when it changes. The redirect is sent only while the TLS listener is really
  serving and its firewall door is open: with the port held by another program, or the firewall unable to
  open it, the page stays plain HTTP and the sensor and card say why. The daemon shuts a door left open by
  an earlier run at its first look, and logs the TLS server's errors at most once a minute with a count.
- **Same-origin only.** The session cookie is `SameSite=Strict`, every write is a POST carrying a
  token from the page it came from, and a request without one is refused — so a page on another site
  cannot make your browser change your device.
- **Optionally off the LAN.** For a device on a tailnet, **Setup page over the tailnet only** (off by
  default, #975) opens the page the way Remote setup does every time and makes `/setup` and `/setup/…`
  answer 404 to the home network, so the clear-text hop is gone: WireGuard carries it. The web port
  decides by the local address the connection arrived on (one of the device's own on the tailnet, IPv4 or
  IPv6), never by a header; loopback is let through; every other path on the port (`/announce`,
  `/camera.*`, `/screen.png`) is unchanged. It counts only while the device is connected to its tailnet
  with an address of its own on it, so with no tailnet the page opens on the home network and nobody is
  locked out; it can be turned off from Home Assistant, the Network tab and the device's settings
  screen. See [tailscale.md](tailscale.md#setup-page-over-the-tailnet-only).
- **Small and bounded.** A request body has a low limit, the favorites list has a maximum, and a URL
  is checked for being an `http`/`https` URL before it is stored.

## What it must do when things go wrong

- **A bad value never breaks the device.** Settings are validated before they are written, and a
  write that fails says which field and why, on the page.
- **A radio URL that does not play** is the device's problem to report, not the page's to guess:
  saving is not testing, and the page says so rather than implying a working station.
- **Too many attempts** to authorize are refused for a while, and the refusal is logged.
- **No lockout.** The tailnet-only switch has no effect while the device is not on a tailnet, and the
  device's own screen can always turn it off.
- **A restart forgets sessions.** That is a feature, not a limitation worth fixing.

## Decided

- **The switch is in Home Assistant as well as on the device.** A Dot across the house is otherwise a
  walk to reach.
- **A Dot opens setup by holding the action button.** It has no screen to ask from. Anyone in the room
  can hold it, which is the same trust a device on a shelf already carries.
- **A session ends seven minutes after the last request**, so typing keeps it alive and an abandoned
  page closes itself.

- **The page shows what is set now**, including a SIP username when there is one. Getting this far
  took a press on the device, so the page may say what it is editing. A password is never shown.
- **A Dot out of the box has to be able to join a network by itself.** The page needs a network to be
  reachable, so this is Bluetooth provisioning (or a hotspot), and it is the piece that makes a fresh
  Dot usable by somebody who was handed one. Until it is built, a Dot's first network still comes
  from the installer over USB.

## Built so far

- The web port is its own feature, so a Dot has one at all.
- Setup mode: off by default, opened from Privacy on the screen, from Home Assistant, or by holding
  the action button; closes seven minutes after the last request, or an hour after opening.
- A press on the device lets one waiting browser in. Asking five times with no press stops being
  allowed for ten minutes. The screen and the Spot's face say when a browser is asking.
- The page writes the **time zone** and **Wi-Fi**: it scans, adds a network keeping the ones already
  saved, and forgets one on request.
- **Wake word scores**, to pick a threshold by watching, and **recording takes of a word** (What it may
  hear, above).

## Still to build

- Radio favorites and the SIP account, which arrive with the local radio (M2).
- The device's name: it is set at install because Home Assistant knows the device by it, so changing
  it is more than a form field.
- Bluetooth provisioning, for the Dot that has no network yet.
