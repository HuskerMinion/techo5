# Plan: wake words from add-ons (`wake1`)

Status: built (#866, v1.6.73). The reference is [Wake words](addon-api.md#wake-words-wake1) in
addon-api.md; this page keeps the plan and, in section 8, the decisions behind it.

A general interface in the add-on API that lets an unprivileged add-on supply wake words to TECHO5
(GitHub issue #866). An add-on reads room audio through `mic1`, runs whatever detector it brings in
its own process, registers its wake words so they appear in the device's wake word selects, and
reports detections by `mic.sock` sequence number and sample offset.

TECHO5 contains nothing specific to any vendor or engine. Any wake word engine that runs on the
device uses the same protocol and goes through the same routing, arbitration, and privacy gates as
TECHO5's own detector.

## 1. Scope

### Capability and consent

- **Capability:** `wake.detect`, requiring `api1`, `mic1`, and `wake1` in the catalog's `requires`.
  The API level in `addon.json` stays `1`.
- **Prerequisite:** `wake.detect` requires `mic.listen` in both `addon.json` and the catalog entry
  (`catalog.ValidCapabilities` refuses `wake.detect` alone). An add-on cannot report wakes against
  `mic.sock` frames without holding `mic.listen`.
- **Consent screen:** `wake.detect` has its own line on the consent screen, drawn in **bold** in
  every screen language (as `mic.listen` and `voice.transcripts` are), and pinned in
  `catalog.Shown`. An update that adds `wake.detect` asks for consent again:

  > **Adds wake words to this device and starts a voice turn whenever it reports hearing a wake word you chose from it.**

- **Devices:** Every device family with microphones (`show`, `spot`, `dot`). On a device without
  microphones (such as the Skylight Calendar, `!layout.HasMicrophone()`), every `wake.*` op answers
  `unavailable`, as `mic.*` does. The Android Panel does not run Linux add-ons (`addons.Here` is
  false) and is outside this interface.

### Wake word selects and slots

- An add-on holding `wake.detect` registers one or more wake words at runtime with `wake.register`,
  up to **8 words per add-on** and **16 across all add-ons**.
- Registered words appear in the device's assistant wake word selects alongside stock, uploaded
  (`lib/wake/own.go`), and Home Assistant-offered (`lib/wake/external.go`) words:
  - Home Assistant's **Wake word 1** and **Wake word 2** selects (`wake.Lib().Advertise()`,
    `wakeword.Answer`);
  - the device's on-screen settings sheet (`feature/display/sheet.go`) and setup page
    (`feature/setup/speaker.go`).
- When an add-on registers or unregisters words after Home Assistant is already connected, TECHO5
  coalesces changes over 500 ms and triggers `wakeword.ReconnectWhenIdle()` (as `turn.style` looks
  and add-on entities do) so Home Assistant refreshes the select options without interrupting an
  active turn.
- **Assistant slots only (stage 1):** Add-on wake words can be selected in assistant slots 1 and 2
  (`0..wakeword.Slots-1`). They are excluded from the **Stop word**, **Hang-up word**, and
  **Command word** selects (`detect/stopword.go`, `hangup.go`, `command.go`), which load `.tflite`
  models into `detect.Engine`. TECHO5's built-in Stop word (`StopSlot = 100`) keeps running as
  usual.

### ID namespace and display names

- **Local ID:** The add-on names each word with a local `id` matching `addonapi.ValidName`
  (`^[a-z][a-z0-9_]{0,31}$`).
- **Global ID:** The daemon namespaces every registered word as:

  ```
  addon_<addon>_<local-id>
  ```

  where `<addon>` is the add-on's id with dashes as underscores, the same pattern add-on entities
  use in Home Assistant (for example `addon_custom_wake_alexa`). The form uses only characters every
  Home Assistant wake word select and Voice Support accept.
- **Reserved prefix:** `addon_` is reserved for add-on words. A wake word sent from the setup page
  (`OwnID`) whose id would start with `addon_` is refused, and a Home Assistant offer (`Adopt`) with
  such an id is ignored, so no stock, uploaded or Home Assistant model can take an add-on word's id.
  Add-on words are never files, so `lib/wake` and `wake.Purge` never see them.
- **Collisions between add-ons:** Two add-ons could map to the same global id (`a-b` + `c` and `a` +
  `b_c`). The first registration holds it; a second one from another add-on is refused
  (`bad_request`, "that wake word id is taken by another add-on").
- **Display name (`phrase`):** The add-on supplies a `phrase` (trimmed UTF-8, 1 to 40 characters,
  no control characters, no invisible or text-direction characters from `lib/unseen`) and an
  optional BCP-47 `languages` list (checked by `wake`'s `languageTag`, default `["en"]`).
- **Owner attribution in the phrase:** Home Assistant keys its wake word selects by phrase rather
  than by ID (`lib/wake/library.go`). To prevent an add-on from impersonating or shadowing a stock
  or uploaded word, and so the owner can always see who owns a word, the daemon appends the
  add-on's reviewed catalog name (`catalog.Addon.Name`, never self-chosen by the add-on):

  ```
  <phrase> (<Add-on Name>)
  ```

  For example, `"Alexa"` registered by an add-on named `"Custom Wake"` is advertised as
  `"Alexa (Custom Wake)"`. That exact formatted phrase is what `conversation.phraseFor(slot)` sends
  in `VoiceAssistantRequest.WakeWordPhrase`, so Home Assistant resolves slot 1 and slot 2 to the
  right Assist pipeline.
- Within one add-on, duplicate local IDs update the word in place; duplicate phrases (case-folded)
  are refused (`bad_request`). In `Library.Advertise()`, disk words are laid down first, then
  add-on words (sorted by global ID), then Home Assistant offers, so an add-on can never shadow a
  word on disk.

## 2. Reporting a wake

### Sequence number and sample offset

`mic1` delivers 20 ms mono frames (`320` signed 16-bit samples at 16 kHz) over `mic.sock`, each
stamped with a per-add-on `uint64` sequence number `seq` starting at 1 (`pkg/addonapi/serve/mic.go`).

When an add-on detects one of its wake words, it calls `wake.report` with:

- `id`: the add-on's local word ID;
- `seq`: the `mic.sock` frame sequence number where the wake word **ends** (where the user's
  request starts);
- `offset` (optional): sample offset within frame `seq`, `0` to `320` (default `320`, the end of
  frame `seq`);
- `start_seq`, `start_offset` (optional): where the wake word began, if the add-on knows it (must
  fall before `(seq, offset)` and within 2 seconds of it);
- `score`: finite float in `(0, 1]`, the detector's confidence score;
- `cutoff` (optional): finite float in `[0, 1]`, the threshold the detector judged `score` against.

To map a per-add-on `seq` back to TECHO5's own audio buffer without trusting any clock or audio
from the add-on:

1. `mic.Source` keeps a monotonic `totalSamples` counter incremented by `320` each time
   `s.remember(frame)` appends a frame to its 10-second (`mic.Held`, 160,000 samples) ring.
2. When `addonhost/mic.go` pushes a frame to `serve.PushMicFrame`, it passes that frame's starting
   `samplePos` and capture timestamp.
3. `serve` records `(a.mic.seq → samplePos, capturedAt)` in a fixed 512-entry per-add-on ring
   (~10.24 s, ~12 KB, zero heap allocations per frame). The ring is cleared whenever `mic.sock`
   drains on mute, call or camera talk-back, `mic.stop`, or disconnect.
4. On `wake.report`, TECHO5 resolves `(seq, offset)` to exact `endSample = samplePos + offset` and
   `endAt = capturedAt + offset / 16000 s` in `mic.Source`'s ring.

### What TECHO5 does with an accepted wake

Once validated, an add-on detection enters the **same path** as TECHO5's own detector from
`OnDetect` onward (`feature/detect/detect.go`):

- **Slots and routing:** TECHO5 finds the active assistant slot (`0` or `1`) holding
  `addon_<addon>_<id>` and runs `routeFor(slot, heard)` with the same call, `CallWake`,
  `FarEndTalking`, talk-back, wake-takes, and turn-open rules.
- **Command-word contest and direction:** `d.direction.set()` and `d.wakeHeard(slot)` run as usual
  (if command words are loaded over music, `contest` settles between them).
- **Stop word handling:** TECHO5's built-in Stop word (`StopSlot`) keeps running in
  `detect.Engine`. Saying `"<add-on wake word>, stop"` over music, video, or a ring works as it
  does for built-in words: the wake opens the turn and `StopSlot` catches `"stop"` through
  `voice.Interrupt()`. An engine that hears the "stop" itself, as Amazon's ALEXA model set does,
  reports it with `wake.report`'s `stop` (`detect.ReportAddonStop`): taken as `StopSlot` would be,
  only within 2 s after a wake of the same word that the same add-on reported and TECHO5 took on
  this device (not necessarily the device that won the turn: `StopSlot` is not arbitrated either),
  once, and only while something sounds.
- **Nearest-device arbitration (`feature/nearest`):** Runs unchanged (`nearest.Get().Woke` /
  `WokeGated`). Standout clarity (`mic.Get().Standout(heard)`) is measured from TECHO5's own
  microphone buffer, never from the add-on's `score`. Devices arbitrate by exact wake word id: two
  devices using the same add-on word arbitrate against each other, and an add-on's `"Alexa"`
  (`addon_<addon>_alexa`) and microWakeWord's `"alexa"` count as different words, as two different
  stock words do today.
- **Voice pipeline start and wake audio (`feature/voice/wakeaudio.go`):**
  - Every sample sent to Home Assistant comes from TECHO5's own `mic.Source` history ring. The
    add-on never supplies audio bytes.
  - **Command audio** begins cleanly at `endSample` (and includes everything spoken between
    `endSample` and turn open, such as during `nearest` arbitration, up to `mic.Held`). The wake
    word itself is not leaked into speech-to-text.
  - **Wake word audio for Home Assistant's verifier** (when Home Assistant subscribed with
    `VOICE_ASSISTANT_SUBSCRIBE_WAKE_WORD_AUDIO`): TECHO5 slices up to `mic.Confirming` (2 s) ending
    at `endSample` from `mic.Source`, clamped by `busyAt + watchTick` (never reaching back into a
    call, talk-back, or mute) and falling back to a plain start if less than `wakeAudioMin` (1 s)
    remains. `(seq, offset)` is taken as the word's end, so TECHO5 does not add the 300 ms
    `wakeAudioTail` wait used for microWakeWord's mid-word firing. An add-on whose detector fires
    before the word ends sets `"tail": true` on the word in `wake.register`, and TECHO5 then waits
    the same 300 ms (or less, when the turn would open later anyway) before cutting the wake audio.
  - `VoiceAssistantRequest` fields 6–10 carry `wake_word_id` (`addon_<addon>_<local-id>`),
    `wake_word_audio_bytes` (and `wake_word_audio_bytes2` for dual-channel Home Assistant ≥ 2026.6),
    `wake_word_probability` (`score`), and `wake_word_probability_cutoff` (`cutoff`, omitted when
    0).
- **Diagnostics and events:** `Last wake score` (`d.score`), `esphome.techo5_voice`, and stage 4
  `turn` events (`wake_word`, `wake_score`) record the wake like any local wake.

### Refusals

| Condition | Code | Notes |
| --- | --- | --- |
| Add-on lacks `wake.detect` or `mic.listen` | `denied` | Checked on every request |
| Device has no microphone | `unavailable` | Same as `mic1` |
| `id` is not registered by this add-on | `not_found` | Add-on identity from `SO_PEERCRED` only |
| Word is registered, but not selected in slot 1 or 2 | `busy` | Unselected words can never open a turn |
| Microphones muted, `SoftwareCut`, or unmute settle active | `busy` | Checked independently of `mic.sock` |
| Call (when `routeFor` ignores or `FarEndTalking`), camera talk-back, or wake-takes active | `busy` | `mic1` also withholds frames + 1 s tail |
| Voice turn already in `listening` phase | `busy` | Interrupting `thinking` or `replying` is allowed, as for built-in words |
| Slot is in refractory (`800 ms` since last accepted wake) | `busy` | Matches `detect.Refractory` |
| `seq == 0`, future `seq` (not yet sent), `seq` cleared by mute/call/`mic.stop`, evicted from ring, or older than **4 s** | `bad_request` | 4 s cap leaves room for 2 s pre-wake + ~2.2 s `nearest` inside `mic.Held` (10 s) |
| Invalid `offset` (`< 0` or `> 320`), `score` (not in `(0, 1]`), `cutoff` (not in `[0, 1]`), or `start` past `end` | `bad_request` | Strict JSON decoding also refuses unknown/duplicate keys |
| Rate limit exceeded | `rate_limited` | Counts as a strike toward the 1-minute disconnect/ban |

## 3. Root stays refused

The sandbox rules in [addon-api.md](addon-api.md) and `feature/addons/proc.go` do not change:

- **No root on the API:** `SO_PEERCRED` refuses `uid == 0` on `api.sock` and `mic.sock`. The
  manifest and catalog validator continue to refuse `"api": 1` combined with `"root": true`.
- **Own user and limits:** Every `wake1` add-on runs as its own dedicated UID (`30000..30999`),
  with `PR_SET_NO_NEW_PRIVS`, `RLIMIT_NPROC` (128), `RLIMIT_AS`, minimal environment
  (`TECHO5_ADDON_API`, `TECHO5_ADDON_BIN`, and `TECHO5_ADDON_TMP` when `tmp_mb` is set),
  `oom_score_adj = 900`, `Pdeathsig = SIGKILL`, and sockets owned `0600` by its UID inside a
  root-owned `0711` folder in `/run/techo5-addons/<id>/`.
- **No code loaded into `echod`:** TECHO5 never loads add-on shared libraries or third-party wake
  engines into its own process. TECHO5 Linux stays `CGO_ENABLED=0`.
- **Nothing Amazon-specific:** No vendor library names, firmware paths, chroot helpers, or
  hardcoded phrases appear anywhere in TECHO5.
- **Helpers that need root:** If an out-of-tree engine requires root (for instance, to run inside a
  chroot of another filesystem), that helper stays outside TECHO5's add-on API and passes its
  detections over its own local IPC to an unprivileged add-on process running as the add-on's UID.
  Only the unprivileged add-on connects to `mic.sock` and `api.sock`.

## 4. Safety and abuse

- **Selected words only:** An add-on can never open a turn when none of its registered words is
  selected in slot 1 or slot 2. If the owner selects `"No wake word"` or a built-in word, every
  `wake.report` from the add-on is refused (`busy`).
- **Rate limits and bans:**
  - `wake.report`: burst of **2**, then **1 every 2 seconds** per add-on (`rate_limited`, counts as
    a strike), in addition to the **800 ms** per-slot refractory (`busy`).
  - `wake.register` and `wake.unregister` together: burst of **8**, then **1 every 5 seconds** per
    add-on (`rate_limited`, counts as a strike), preventing reconnect storms against Home Assistant.
  - Existing connection limits still apply: 20 requests/s (burst 40), 64 KB max message, 4
    connections, 64 in-flight requests, and **20 limit/parse strikes within 1 minute** disconnects
    and bans the add-on for 1 minute (shown on its card on the setup page).
- **Owner visibility:**
  - Every add-on wake word carries `(<Add-on Name>)` in Home Assistant, on the device settings
    sheet, and on the setup page.
  - While the add-on receives room audio over `mic.sock`, `mic1`'s listening pill (Shows and Spot)
    and diagnostic Home Assistant sensors (*Add-on listening*, *Add-on listening names*) remain
    active.
- **Lifecycle, boot order, and fallback:**
  - At boot, `detect` starts (Device phase, Order 40) before `addons` and `addonhost` (Network
    phase, Orders 98–99). If `state.json` has a saved add-on wake word, slot 1 temporarily runs
    `wake.DefaultModel` (`okay_nabu`, or the first disk model) without overwriting `state.json`.
    When the add-on connects and calls `wake.register` for that saved ID, TECHO5 reconciles the
    slots, activates the add-on word, and notifies the add-on via `wake.active`.
  - When an add-on **stops, crashes, or closes its last API connection**, TECHO5 unregisters all of
    its words in memory at once. Any active slot using one falls back immediately (`okay_nabu`, or
    off if `NoneChosen`) and loads the built-in detector so the device is never left deaf.
    `state.json` keeps the saved choice across a transient restart so the word comes back when the
    add-on restarts.
  - When the owner **disables** the add-on on the setup page, the same holds: the slot falls back
    in memory, `state.json` keeps the choice, and the word comes back when the add-on is enabled
    again and registers it.
  - When an add-on is **removed** (or updated to a version without `wake.detect`), TECHO5
    unregisters its words, clears any `addon_<addon>_*` entries from `state.json`, falls back active
    slots to default, and triggers `ReconnectWhenIdle()`.
- **Logs:** Accepted wakes write the normal `"wake detected"` log line with `"addon": <id>`.
  Refusals, rate limits, and stale-sequence errors are throttled to **at most once per minute per
  add-on and reason** via `serve.Server.logs` (`logLimit`), so a broken add-on cannot flood logs or
  wear eMMC.
- **Catalog review rule:** Mirrors `mic1`. A catalog-listed `wake.detect` add-on must perform wake
  detection on the device, never stream room audio off-device, ship no proprietary vendor binaries,
  and document its wake words and engine in its README. An add-on that relies on a helper outside
  TECHO5's add-on API (such as an engine that needs root, section 3) names that helper and what it
  runs as in its README and listing; the catalog lists only the unprivileged add-on.

## 5. Protocol sketch

All messages travel over the existing `api.sock` (`TECHO5_ADDON_API`) using the standard add-on API
framing: a **4-byte big-endian length prefix** followed by that many bytes of strict UTF-8 JSON
(lowercase ASCII keys, no duplicate keys, no unknown keys, max 64 KB). `hello` with `{"api": 1}` is
sent first on every connection.

Audio frames continue to flow over `mic.sock` (`mic1`) with their existing 12-byte big-endian
header (`seq uint64`, `flags uint16`, `samples uint16`) + 640 bytes of S16_LE PCM.

### `wake.register`

Registers (or updates the phrase/languages of) one wake word owned by this add-on.

Request:
```json
{"id": 10, "op": "wake.register", "args": {
  "id": "alexa",
  "phrase": "Alexa",
  "languages": ["en"],
  "tail": false
}}
```

Response:
```json
{"id": 10, "ok": true, "result": {
  "id": "alexa",
  "wake_word_id": "addon_custom_wake_alexa",
  "phrase": "Alexa (Custom Wake)",
  "active": true,
  "slot": 1
}}
```

`tail` (optional, default `false`): `true` when the detector fires before the word ends, so TECHO5
waits up to 300 ms past the reported sample before cutting Home Assistant's wake word audio (see
"What TECHO5 does with an accepted wake").

`slot` is `1` or `2` when the word is currently selected (for example, restored from `state.json`),
or omitted (`0`) when `active` is `false`. Registering a 9th word for one add-on (or 17th across
all add-ons) is answered `busy`.

### `wake.unregister`

Removes one previously registered wake word. If a slot is using it, TECHO5 falls back that slot
immediately and refreshes Home Assistant when idle.

Request:
```json
{"id": 11, "op": "wake.unregister", "args": {"id": "alexa"}}
```

Response:
```json
{"id": 11, "ok": true, "result": {}}
```

Unregistering an unknown `id` is answered `not_found`.

### `wake.status`

Returns all wake words currently registered by this add-on and which slots, if any, select them.

Request:
```json
{"id": 12, "op": "wake.status", "args": {}}
```

Response:
```json
{"id": 12, "ok": true, "result": {
  "words": [
    {"id": "alexa", "wake_word_id": "addon_custom_wake_alexa", "phrase": "Alexa (Custom Wake)", "active": true, "slot": 1},
    {"id": "computer", "wake_word_id": "addon_custom_wake_computer", "phrase": "Computer (Custom Wake)", "active": false}
  ]
}}
```

### `wake.report`

Reports a wake word detection anchored to a `mic.sock` sequence number and sample offset.

Request:
```json
{"id": 13, "op": "wake.report", "args": {
  "id": "alexa",
  "seq": 14820,
  "offset": 192,
  "start_seq": 14785,
  "start_offset": 64,
  "score": 0.94,
  "cutoff": 0.85
}}
```

`offset`, `start_seq`, `start_offset`, and `cutoff` are optional. When `offset` is omitted, it
defaults to `320` (the end of frame `seq`).

Accepted response:
```json
{"id": 13, "ok": true, "result": {"accepted": true, "slot": 1}}
```

Refusal examples:
```json
{"id": 14, "ok": false, "error": {"code": "busy", "message": "wake word is not selected in any slot"}}
{"id": 15, "ok": false, "error": {"code": "bad_request", "message": "seq 14200 is older than the 4s freshness window"}}
{"id": 16, "ok": false, "error": {"code": "rate_limited", "message": "at most 1 wake report every 2 seconds"}}
```

### `wake.active` event (daemon to add-on)

Sent to every connection that has said `hello` whenever the set of **this add-on's own** registered
words selected in slots 1–2 changes. The add-on is never told which stock words or other add-ons'
words are selected.

```json
{"event": "wake.active", "data": {
  "words": [
    {"id": "alexa", "slot": 1}
  ]
}}
```

Home Assistant's per-slot threshold sliders do not apply to add-on words and are not passed on:
the add-on owns its sensitivity in its own settings. The sliders keep their values and apply again
when the slot goes back to a TECHO5 word.

When `words` is empty, none of the add-on's words are selected; a well-behaved add-on calls
`mic.stop` and pauses its models until `wake.active` lists a word again.

### Limits summary

| Limit | Value |
| --- | --- |
| Registered words | 8 per add-on, 16 across all add-ons (`busy` past that) |
| Local `id` | `^[a-z][a-z0-9_]{0,31}$` |
| `phrase` | 1 to 40 UTF-8 characters, no control or invisible/bidi characters |
| `languages` | up to 20 BCP-47 tags (same rule as `wake/own.go`) |
| `wake.register` + `wake.unregister` | burst 8, then 1 every 5 s (`rate_limited`, strike) |
| `wake.report` | burst 2, then 1 every 2 s (`rate_limited`, strike); 800 ms per-slot refractory (`busy`) |
| Sequence freshness | at most 4 s behind the latest sent `mic.sock` frame (`bad_request`) |
| `seq → samplePos` ring | 512 frames (~10.24 s) per add-on, cleared on mute, call/talk-back, `mic.stop`, or disconnect |

## 6. Cost

- **CPU:** TECHO5's own wake word detector **stops for any slot using an add-on wake word**. When
  slot 1 selects an add-on word, `detect.Engine.Clear(0)` unloads that slot's `.tflite` model and
  drops the `microwakeword` or `openwakeword` backend if no other slot needs it (freeing ~10% of a
  core for microWakeWord or ~75% for openWakeWord on a Dot). If slot 2 uses a built-in word,
  `detect.Engine` runs only slot 2. The built-in Stop word (`StopSlot`) keeps running when enabled.
  `mic1` delivery plus the O(1) `seq` ring update adds under 1% CPU.
- **Memory:** ~12 KB per add-on for the 512-entry `seq → (samplePos, time)` ring (beside `mic1`'s
  10 KB frame ring) and a few KB for registered word metadata. `mic.Source`'s existing 10 s history
  ring (320 KB) is reused as-is.
- **eMMC:** **0 MB/day added.** Nothing is written to flash per wake, per frame, per registration,
  or per refusal. All state lives in RAM. `state.json` is written only when the owner changes a
  select or removes the add-on, and refusal logs are rate-limited to once per minute per add-on and
  reason.
- **Latency target:** Under **10 ms** from `wake.report` sent on `api.sock` to TECHO5 entering
  `OnDetect` (chime, music duck, `nearest` claim, and turn open) — less than half of one 20 ms
  audio frame.

## 7. Staging, tests, and PR review

### Staging

1. **Stage 1 (`wake1` core):**
   - `echod/pkg/addonapi`: `LevelWake1`, `CapWakeDetect`, wire types, limits, and Go client helpers
     (`WakeRegister`, `WakeUnregister`, `WakeStatus`, `WakeReport`, `WakeActiveOf`).
   - `echod/internal/feature/addons/catalog`: `wake1` in `Features`, `wake.detect` requires
     `mic.listen`, bold consent line in all screen languages, included in `catalog.Shown`.
   - `echod/internal/hardware/mic`: monotonic `totalSamples` counter on `mic.Source` and an exact
     sample-indexed history-plus-live-frames helper (`ListenFromSample`).
   - `echod/pkg/addonapi/serve`: 512-entry `seq → (samplePos, time)` ring in `mic.go`; `wake.go`
     for `wake.*` ops, `wake.active` event, rate limits, strikes, and disconnect/revoke teardown.
   - `echod/internal/lib/wake`: `KindAddon` and in-memory add-on word list on `Library` (included in
     `Advertise()` and assistant lookup, excluded from `stopword.go`, `hangup.go`, `command.go`,
     and `Cached`/`Purge`).
   - `echod/internal/feature/detect`, `feature/voice`, `feature/addonhost`: bridge `wake.report`
     into `OnDetect` → `routeFor` → `WakeCrossed` → `wakeHeard` → `nearest` → `voice` with
     `endSample` slicing; clear local detector on add-on slots; restore saved add-on choice after
     boot registration; immediate fallback to default on stop/crash/remove.
   - `echod/cmd/techo5-addon-fake`: interactive `select` / `unselect` commands and `wake.report`
     sequence validation against `-mic file.wav`.
   - `docs/addon-api.md`: add the `Wake words (wake1)` section.
2. **Stage 2 (deferred, only if needed after real use):**
   - Add-on near-miss reporting, or Stop-word participation
     (kept out of stage 1 so the first PR stays focused and easy to audit).

### Automated tests

Every PR passes `go test ./...` across the default, `dot`, `spot`, and `panel` build tags, `go vet`,
and `gofmt`, covering:

- **Security and protocol:** `SO_PEERCRED` root refusal; `wake.detect` refused without `mic.listen`
  in manifest and catalog; global ID namespacing and phrase spoofing/collision checks; unknown or
  unselected word refusal; rate limits and 20-strike ban; throttled refusal logging.
- **Audio alignment:** exact `seq + offset` slicing from `mic.Source` across dropped `mic.sock`
  frames and delayed `nearest` arbitration; wake audio for Home Assistant sliced from device buffer
  only and clamped by `busyAt + watchTick`; stale (> 4 s), future, post-mute, and post-call `seq`
  refusals.
- **Lifecycle and routing:** boot-order restore when the add-on registers after `detect.Start`;
  crash/stop immediate fallback to `okay_nabu` without wiping `state.json`; uninstall clearing
  saved slot IDs; `routeFor` gates (mute, call, talk-back, wake takes, already listening);
  `detect.Engine` unloading local backends when slots use add-on words.

### Reviewing a third-party PR and device tests

A third-party PR built against this spec is reviewed for:

- strict adherence to the protocol, namespace, and refusal rules above;
- zero Amazon-specific code, zero cgo additions on Linux, and zero added daily eMMC writes;
- clean `go test ./...` (all tags), `go vet`, and `gofmt`;
- **real-device tests on both an Echo Dot and an Echo Show** (with a small test add-on speaking
  `mic1` + `wake1`):
  1. Registering a word and selecting it in Home Assistant (and on the Show's settings sheet);
     confirming local detector CPU drops when slot 1 uses the add-on word.
  2. Live wakes in quiet and over playback: verifying < 10 ms handoff, clean command start in
     speech-to-text, Home Assistant wake-word audio verification (when enabled), and `nearest`
     arbitration with a second device.
  3. Built-in Stop word still interrupting music, timers, and replies.
  4. Refusals while muted, during a call or camera talk-back, when unselected, on stale `seq`, and
     under rate-limit flood.
  5. Stopping, crashing, and removing the add-on: verifying immediate fallback to the default wake
     word and clean select refresh in Home Assistant.

## 8. Decisions (maintainer, 2026-12-09)

1. **Names:** `wake1` (catalog `requires`), `wake.detect` (capability), `wake.register` /
   `wake.unregister` / `wake.status` / `wake.report` (ops) and `wake.active` (event), as written.
2. **Global ID:** `addon_<addon>_<local-id>`, with the add-on id's dashes as underscores, as add-on
   entities use; the `addon_` prefix is reserved (section 1).
3. **Wake word audio:** `(seq, offset)` is taken as the word's end with no 300 ms wait; an add-on
   sets `"tail": true` in `wake.register` when its detector fires before the word ends.
4. **Nearest device:** by exact wake word id; an add-on's word and a microWakeWord word with the
   same phrase are different words.
5. **Threshold sliders:** ignored for add-on words and not passed on; the add-on owns its
   sensitivity.
6. **Stop word:** stays TECHO5's own (`StopSlot`); add-on words go in assistant slots 1 and 2 only.
7. **Disabled add-on:** keeps the saved slot choice, as a crash or restart does; only removal (or an
   update that drops `wake.detect`) clears it.
8. **Catalog rule:** `mic1`'s rule, plus the helper line in section 4.
