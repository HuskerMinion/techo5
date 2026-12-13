# Alarm panel sheet (plan, for the owner's review)

Asked for in #999 (karlbofinger): arm and disarm an alarm panel, Alarmo or any other
`alarm_control_panel`, from the screen, not only see its state.

## Today

- **Tessera:** an alarm panel's tile shows its state and a shield icon. A tap does nothing
  (`tessera/screen.go` `tapService` has no case for it), and there is no card for it
  (`display/tessera.go` `tessSheet`).
- **Drawn dashboard:** an `alarm-panel` or mushroom alarm card becomes a tile that shows the
  state (`dashboard/lovelace.go` `entityCards`). There is no card for it either.
- **What we already have:** sheets that open over a page from a tile (the light's colors, the
  thermostat, the fan, the player), shared by both dashboards. There is also the PIN keypad of the
  Settings Lock (`display/pin.go`).

## What it does

A tap on an alarm panel's tile, on either dashboard, opens an **alarm sheet** over the page. It
shows three things:

- **The state**, in words and color: Disarmed, Armed home, Armed away, Armed night, Armed vacation,
  Custom bypass, Arming, Pending, Triggered.
- **The buttons the panel supports**, read from its `supported_features`:
  - while disarmed: Arm home, Arm away, Arm night, Arm vacation, Custom bypass (Trigger is left out);
  - while armed, arming, pending or triggered: Disarm.
- **A number keypad**, when the panel asks for a code (`code_format: number`). The code is needed
  to disarm, and to arm only when `code_arm_required` is true. The keypad's look is the Settings
  Lock's: dots for the digits, Clear and Enter.

On a button (and Enter, when a code is needed), the sheet calls
`alarm_control_panel.alarm_<action>` on the entity, with `code` when one was entered. Home
Assistant checks the code; the device never knows whether it is right except by the state that
follows. The sheet stays up showing Arming or Disarming, and it shows the new state once Home
Assistant reports it. A state that has not changed after 5 s reads "Not accepted" and clears the
keypad.

Panels with a **text code** (`code_format: text`) get the state and the buttons that need no code.
A text keyboard can come later if anybody asks.

## Security and safety

- **The code is never stored or logged.** It lives only in the sheet's memory until it is sent, then
  it is cleared. It is cleared too when the sheet closes, times out, or the screen sleeps. The log
  line for the call names the entity and the action, never the code. A test holds that no `code`
  value reaches the log or `state.json`.
- **Digits never show.** The keypad shows a dot per digit, and nothing is echoed in Home Assistant
  entities or the setup page.
- **Only over an encrypted link.** The code goes to Home Assistant in the device's action call, so
  the keypad is offered only when Home Assistant's link has a real encryption key (the same check
  that gates SSH keys, `security.encrypted()`). Without one, the sheet shows the state and says
  "Set an encryption key to use the keypad."
- **Wrong codes back off.** After 3 codes that were not accepted, the keypad locks for 30 s, then
  60 s, then 2 min, doubling up to 5 min. This happens per device and is not saved, so a restart
  clears it. Home Assistant and Alarmo keep their own rules besides.
- **The sheet closes itself** after 30 s without a touch, as the PIN pad does.
- **The Settings Lock does not apply:** arming and disarming are part of using the home, and the
  alarm's own code is the gate. A panel with no code (`code_format: null`) arms and disarms with a
  tap, as it does in Home Assistant's own card. That is the owner's choice when they set the panel up.
- **No voice path.** Nothing here adds arming or disarming by voice.

## Where it works

Every screen build that has the sheets: the Show 5 and 8, the Skylight, the ThinkSmart View, the
Smart Clock, and the Panel. The Spot is left out for now: its round sheets are separate
(`color_sheet_spot.go`), and Tessera does not run there.

## Size and flash

- **Code:** about 400 lines plus tests:
  - `display/alarm_sheet.go`: the sheet, its parts and taps, and the back-off;
  - drawing for the Show and the Panel;
  - `tessSheet` and the drawn dashboard's tile tap opening it;
  - `tessera` and `dashboard` reading the panel's attributes;
  - words in every catalog language.
- **Golden screens:** new screens for the sheet disarmed, armed and triggered, the keypad, and the
  lockout.
- **Flash:** none. Nothing is saved.
- **Estimate:** a day or two, then the usual [ring] and Gemini checks and the owner's look at the
  screens.

## Questions for the owner

1. Does a tap on the tile open the sheet (as the thermostat does), or does a long press open it
   with the tap doing nothing? Recommended: **tap opens**, since a tap does nothing there today.
2. Is the back-off right (3 tries, then 30 s and doubling to 5 min)?
3. Is Trigger (the panic button) left out? Recommended: **yes**, since a false alarm from a
   brushed screen costs more than the button is worth.
