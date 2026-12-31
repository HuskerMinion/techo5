# What a TECHO5 device contacts on the internet

If you filter outbound traffic (an egress firewall, Pi-hole, a router's block list), this page says
what to allow. It lists the internet hosts the device itself reaches out to, which feature uses each,
when, and how to turn it off where it can be turned off.

Everything here is outbound and started by the device. Nothing on the list comes in. Traffic on your
own network is not listed: Home Assistant, Music Assistant, your cameras, go2rtc, a SearXNG server, a
model server of your own, a time server you set, and the phones and computers that open the setup
page. All the hosts below are reached over HTTPS (port 443), apart from the time servers (NTP, UDP
123) and the sign-in check (plain HTTP, port 80).

Logs hide web addresses on purpose, so a log you share does not give away a place, a station or an
account. A line such as `radio: listing stations ... <url-1>` names the feature, and this table says
what that feature asks.

Most of this is on demand. Without Home Assistant, a photo, a radio station or an add-on you did not
add, the device asks for much less. A device that can reach only your own network keeps working as
before: what it cannot reach is the item that feature adds (a forecast, a station list, an update).

## The hosts

| Host | Used for | When | Can be turned off |
|---|---|---|---|
| `github.com`, and the GitHub download hosts it redirects to (`*.githubusercontent.com`) | Checking for a newer TECHO5 and downloading it; the add-on catalog; the Japanese and emoji fonts and the person-detection model, each fetched once | Update check: 5 minutes after start, then every 24 hours, when you press **Check for updates**, and when you change the **Update channel**. A download starts only when you press Install, or at night if **Install updates automatically** is on. Add-on catalog: about every 6 hours, retried sooner after a failure. Fonts and model: once, when a Japanese screen language, emoji or person detection first needs them | The update check and the catalog cannot be turned off. Nothing is installed without your say-so unless automatic install is on |
| `time.cloudflare.com`, `time.google.com`, `0.pool.ntp.org`, `1.pool.ntp.org`, `2.pool.ntp.org` | Setting the clock (needed for HTTPS and for signed updates) | At boot, then kept running; the daemon asks a few servers in turn | The page's **Time server** is listed first; with none set, the time servers your router offers over DHCP (option 42) are, four at most. The internet's are always asked too, and ntpd picks among all of them, so setting your own does not stop the traffic. To keep it local, block these hosts at your firewall, and only if your own server always answers |
| `api.open-meteo.com` | The device's own forecast, for a device with no Home Assistant weather | Every 30 minutes, and only when a place is set on the setup page and Home Assistant is not connected | Leave **Where this device is** empty, or use a Home Assistant weather entity |
| `geocoding-api.open-meteo.com` | Finding the latitude and longitude of the ZIP code or town you type, and the assistant's weather-elsewhere answers | When you save a place on the setup page, and when you ask the assistant about the weather somewhere | Leave the place empty; do not ask the assistant for it |
| `api.weather.gov` | Official weather alerts for a home in the U.S. | Every 3 minutes while alerts are on and a home location is known | **Weather alerts** switch |
| `feeds.meteoalarm.org` | Official weather alerts for a home in Europe | Every 10 minutes while alerts are on and a home location is known | **Weather alerts** switch |
| `gitlab.com` | MeteoAlarm's warning-region map files (about 30 MB, kept small on the device), for a home in a MeteoAlarm country | Downloaded once, then asked about once a month; a failed download is retried after an hour, doubling up to a day | **Weather alerts** switch |
| `api.rainviewer.com` and the tile servers it names | The rain map's radar, worldwide | While the rain map is open, refreshed every 5 minutes | **Radar source**, to use the U.S. radar below instead; close the rain map |
| `tile.openstreetmap.org` | The [Sky screen](setup.md#the-sky-screen)'s map | While that screen shows a part of the map it has not kept | **Sky screen** off, as it is unless you turn it on |
| `api.adsb.lol` | The Sky screen's aircraft, around the middle of its map (rounded to 0.05 degrees) | Every 8 seconds while that screen is up, and for a minute after | **Sky screen** off; or a receiver of your own, or `"aircraft": "off"`, in `sky.json` |
| `api.rainviewer.com` and the tile servers it names | The Sky screen's rain | While that screen is up, its list of frames every 5 minutes | **Sky screen** off; or `"radar": false` in `sky.json` |
| `mesonet.agron.iastate.edu` | The rain map's U.S. National Weather Service radar | While the rain map is open, every 5 minutes | **Radar source** |
| `gibs.earthdata.nasa.gov` | The satellite picture under the rain map | While the rain map is open | Close the rain map |
| `de1.api.radio-browser.info`, `de2.api.radio-browser.info`, `fi1.api.radio-browser.info`, `nl1.api.radio-browser.info` | Station lists on the Radio page when Home Assistant's Radio Browser integration is not there, and the assistant's "play a station" | When the Radio page loads or refreshes its lists, and when you ask for a station | Use the Home Assistant token with the Radio Browser integration; a device with neither shows no lists |
| The station's own stream host | Playing a radio station without Home Assistant in the path | While it plays | Play through Home Assistant instead |
| `api.iheart.com`, `us.api.iheart.com`, `opml.radiotime.com` (TuneIn), `rms.api.bbc.co.uk`, and the logo hosts `cdn-profiles.tunein.com` and `ichef.bbci.co.uk` | The song and logo shown for a station on the Now Playing screen | When a station starts, then while it plays | No setting. Home Assistant's own "now playing" data is used first when it has it |
| `lrclib.net` | Song lyrics, timed to the music. Sends the title, artist, and album and length when known | When a song starts, only with the switch on. Off by default | **Lyrics** switch |
| `feeds.megaphone.fm` (ABC and Fox news), `feeds.npr.org` | The news updates the assistant plays, and each episode's audio from its publisher's host | When you ask for the news | Do not ask. You can replace the list with your own feeds in the assistant's settings |
| `controlplane.tailscale.com`, and the other Tailscale hosts the program uses (its login, relay and STUN servers) | Joining and staying on your tailnet, for away-from-home access | While Tailscale is on | Leave Tailscale off (it is off until you turn it on). **Tailscale** on the setup page; a control server of your own can be set there |
| `connectivitycheck.gstatic.com` (plain HTTP) | Noticing a Wi-Fi network that wants a sign-in page, such as a hotel's | When the device joins a network or an address changes, and Home Assistant has not already reached it there; not repeated | No setting; it is a single small request |
| `api.openai.com`, `api.x.ai`, `generativelanguage.googleapis.com` (WebSocket over HTTPS) | A cloud voice model for real-time conversation | Only if you pick that provider and give it your own key | Choose a different provider or none; a relay of your own can replace the address |
| Any page the assistant is asked to read, and the address of a calendar feed you enter (for example a Google Calendar iCal link) | The assistant's page reading, and calendars | Only when you set them up or ask | Do not set them up |

A few hosts depend on you rather than on TECHO5: a photo server, an add-on's own services, a feed or
a stream you add. They are named where you add them.

## What updates need at minimum

To check for and install updates, the device needs:

- DNS and HTTPS (port 443) to `github.com` and the download hosts it redirects to, which end in
  `githubusercontent.com`. GitHub can change those names, so allow the domain rather than one name.
- A correct clock, because HTTPS and the signed update both depend on it. Allow NTP (UDP 123) to the
  servers above, or set **Time server** to one on your network. Without any, the clock comes from
  Home Assistant when it connects. A check that runs before the clock is set waits and tries again.

Nothing else here is needed for updates. The add-on catalog comes from the same `github.com` host, so
the same rule covers it. Everything else in the table is optional, and a device without it still plays,
hears and answers as before.
