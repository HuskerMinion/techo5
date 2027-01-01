# Plan: calendar, event pop-ups, home screen taps, and the night

Five changes to the screen devices, planned together because they share the home screen and its
settings. All five have shipped since, and the calendar's look (6) after them; the user guide is [Calendar](setup.md#calendar) and [Night](setup.md#night), with the actions in [actions.md](actions.md). The plan is kept for history. Decided 2026-09-26: each device shows its own chosen
calendars; the Shows get a month view with events on their days; event pop-ups are off until turned on, and configurable; night hours can be set to any
time; a red night clock is one of the choices for the night.

The Show gets all of it. The Spot gets what fits its small round screen (below). The Dot has no
screen and gets none of it.

## 1. A calendar, from Home Assistant

**Where the events come from.** Home Assistant, not the device. Home Assistant already connects to
the calendars people use, and each shows up there as a `calendar.*` entity:

- **Google (Gmail):** the Google Calendar integration.
- **Apple iCloud:** the CalDAV integration, with an app-specific password from the Apple account.
- **Outlook:** Outlook can publish a calendar as a link, which the Remote Calendar integration reads.
  As far as we know there is no built-in Outlook integration; the link is read-only and refreshes on
  a delay. To be tested before the docs promise it.
- **Anything else** Home Assistant has: its own Local Calendar, other CalDAV servers, ICS links.

The device reads events through Home Assistant's calendar API (`/api/calendars/<entity>`, a start
and an end) with the access it already has (`home_assistant`). One way in for every provider, and
nobody's calendar password is on a device.

**Each device shows its own calendars.** Chosen per device from the calendars Home Assistant has: on
the screen (Settings, a Calendar card), on the setup page, and from Home Assistant (a
`calendar_sources` action taking a list of entities, like `home_cameras` does for cameras). None
chosen: no calendar page, and the date on the home screen does nothing.

**The calendar page (Show 5 and Show 8).** Two views, and a detail window:

- **Month:** the month as a grid, today marked. Each day shows its events as far as they fit: a word
  or two of the title in the calendar's color where there is room, and where there is not, a small
  mark for each event (or a count, "+3", when there are more than fit). The Show 8's bigger screen
  fits more words than the Show 5's. Swipe or arrows for the next and previous month.
- **Day list:** tapping a day opens that day's events as a list: the time, the title and the
  calendar, each calendar in its own color, all-day events at the top. The same list is the "Today"
  view that opens first when there is nothing else asked for.
- **Details:** tapping an event, in the list or on the month, opens a window with all of it: the
  title, the day and time, the calendar, the location and the description when there are any. A tap
  outside it, or Close, returns to where it was opened from.

Events refresh every few minutes while the page is up, and every 15 minutes behind the scenes so it
opens without waiting.

- **Opened by:** tapping the date on the home screen, a Calendar tab in the drawer, by voice ("what's
  on my calendar", "what do I have tomorrow") through an automation like the other voice ones, and a
  `calendar_show` action for automations.

**The Spot.** Its round screen is small, so no full page: "Today" and "Next" (the next one or two
events) on a page reached like its other pages, and the pop-ups below.

## 2. Taps on the home screen

- **The weather** opens the forecast page, the same page a weather question already brings up.
  Small: the page exists, and only the tap is new.
- **The date** opens the calendar page, once there is one. Before a calendar is chosen, a tap there
  does nothing, as now.
- **The next events** of the Dashboard clock style open the calendar as an agenda: the next two
  weeks' events in one list under each day's heading, today's that are over left out. A tap on an
  event opens its details, on a day's heading that day's list, and Month goes to the month. A swipe
  up or down moves through a long one.
- Both already sit on the soft dark backing the home screen gives the weather and the date, so they
  look like something to press. Their touch areas are sized for a finger, and a tap anywhere else on
  the home screen keeps doing what it does today.

## 3. Event pop-ups

**Off until turned on**, per device. When on, an event coming up shows on the screen over whatever is
there, like a timer does: its time, title and calendar, and a tap dismisses it.

Settings, on the screen, the setup page and in Home Assistant:

- **Pop-ups:** off (default) or on.
- **Which calendars** pop up: all of the device's calendars (default when on) or a chosen few.
- **When:** at the start, or 5, 10, 15 (default when on), 30 minutes or an hour before.
- **Sound:** a chime (default when on) or silent. The chime follows the device's volume floor for
  alerts, so it is heard.
- **All-day events:** once, in the morning when the night ends (default when on), or never.
- **At night:** a pop-up during night hours shows but makes no sound and does not light a dark
  screen; it is waiting when the screen next wakes.

A pop-up stays up until tapped or until the event has started and 10 minutes have passed. A tap
takes it down on the other Shows in the house as well, over the same link reminders use: the one up
there, or waiting its turn, or still to come where its lead time is shorter. Home Assistant gets an
event (`esphome.techo5_calendar`) when one shows, for anyone who wants to add to it.

**Optional, off by default:** a "Next:" line under the date on the home screen, with the next event
of the day.

## 4. Night hours, any time

Today the night is one of six presets on whole hours (10 PM to 6 AM and so on). Somebody who goes to
bed at 7 PM, or whose household wakes at different times, cannot say so.

- **Any start and any end,** to the quarter hour: 7:00 PM to 9:30 AM, say. On the screen, the Night
  hours row opens a picker for the start and one for the end. The presets stay as quick choices at
  the top of the list, with "Custom" below them.
- **Home Assistant:** the Night hours select keeps its presets and gains "Custom", and two new
  selects, **Night starts** and **Night ends**, hold the custom times in quarter-hour steps. (The
  ESPHome library the daemon uses has no time or text entities, only selects, numbers, switches and
  buttons, so a select is the way to offer a time.) A `screen_night_hours` action takes a start and
  an end ("19:00", "09:30") for automations.
- **Stored** as `HH:MM-HH:MM`. Today's `22-6` is still read, so nothing changes on an update.
- Both the Show and the Spot.

## 5. A red night clock

As built, the choice is named **Night clock**, not Red clock, with its own **Night clock** select (*Red*, *Red LED* or *Flip*), and the Spot has it too; see [Night](setup.md#night).

A third choice for the night on the Show, beside "Screen off" and "Night light": **Red clock**. The
clock alone, large, in dim red on black, with the backlight at its lowest. Red keeps a dark room dark
and is easy on eyes adjusted to it.

- **The backlight cannot go fully off** while anything shows: the Show's screen is an LCD, and an
  LCD needs its backlight to show anything at all. Lowest backlight plus dim red on black is the
  darkest a visible clock can be. How dark that looks on each panel (Show 5, Show 8) is tested
  before it ships.
- **Its brightness** is the same Night light level setting (1 to 10) the night light uses.
- **A touch** brings the normal screen up at night brightness for a moment, as the night light does,
  then it returns to the red clock.
- On the screen (Display, "At night") and in Home Assistant (`select.<node>_screen_at_night` gains
  "Red clock").
- The Spot's night only dims today; a red clock could come to it later if wanted.

## 6. The calendar's look

Added after the rest, as switches, each on the screen (Settings, Display, Calendar), on the setup
page (Screen) and in Home Assistant. Shared settings can keep them the same on every
screen. The Spot keeps its own Today and Next.

- **Opens on** (Month): the view the clock's date, a voice request and `calendar_show` open: Month,
  Week (this week; the month while Week view is off), Day (today) or Coming up. The clock's next-up
  card still opens its own day.
- **Day timeline** (on): a day on its hours. Events are boxes as long as they last, side by side when
  they overlap. All-day events and the day's weather are in a strip under the header. ‹ › and a
  swipe go to the day before or after. Today has a Today tag, the now line and its past hours shaded,
  and opens an hour before now. Another day opens an hour before its first event. A "Later" pill
  points to an event below, and a bar at the right edge shows where in the day the page is. Off: the
  list it was.
- **Coming up, one line each** (on): the time, the title and the place on one line. Each day's
  heading has "Today", "Tomorrow" or "in 3 days", and the day's weather with the high and low.
  Off: the two-line rows.
- **Month details**: *Full* or *Simple*. Simple is an event of several days as one spanning bar, pointed
  where it runs past the week or the month and with the day it ends, the past days dimmed and
  today's number in a pill. Full adds a timed event's start time in its calendar's color ("9a"),
  icons on a screen bigger than the Show 5, and the next seven days' weather. Full on screens bigger
  than the Show 5, Simple on the Show 5.
- **Event icons** (on): a small picture before a title, by whole words in it: birthday, trash day,
  garbage or recycling, a flight or "fly to", the dentist, the doctor or a checkup, soccer, school,
  picture day or parent-teacher, vacation or a holiday. A word that means too many things alone, like
  "practice" or "appointment", gets no picture. In Coming up, the day and the week; on the month only
  on screens bigger than the Show 5. The words are a table in `calendar_text.go`.
- **Countdowns** (on): "now", "in 25 min" or "in 1 h 30 min" on today's events, the next one filled
  in the accent; and "Vacation in 11 days" on the clock's card for an event of several days.
- **Week view**: seven days on their hours, each headed by its weather, with an all-day strip and
  today's column tinted. A Day, Week and Month switch sits in the header. On screens bigger than the
  Show 5, off on the Show 5.
- **Week starts Monday** (off): the month's rows, its day names and the week view start on Monday
  rather than Sunday.
- **Next up on the clock** (on): while an event is on, or comes up today or within 12 hours, the foot
  of the clock shows it: its time, its countdown, and under it the long countdown and what comes
  next. A tap opens that day. Only when the glance strip has nothing of its own to show: a strip with
  chips (a door, the temperature) stays as it is, with no card. An event on since an earlier day only
  has the card when nothing else is coming up, and then says "until" its end. Not with the Dashboard
  or Agenda styles; not with the Classic clock at any bottom position, nor with another style that
  Clock position puts in a bottom corner. On the night light the countdown is drawn dim, not in the
  accent.
- **Weather in the calendar** (on): the device's own forecast on the days. Nothing without one.

A default that goes by the screen's size is not saved until somebody chooses, so a later change to it
still applies. Sharing Week view or Month details from a big screen sends its value, so a Show 5
linked to it gets that value as a choice of its own, not its default.

**Which calendars.** With more than one calendar, a chip for each sits over the month, in its color.
Too many for a row wrap onto a second, and the rest are a "+N" chip that opens a list of them all. A
tap hides that calendar's events on this screen: in every view, on the clock and in event pop-ups. It
is remembered on the device and is not shared or put in a settings file. A calendar taken off the
device is no longer hidden, and with one calendar nothing is.

## Order of work

Small first, so each can go out in a release on its own:

1. **Night hours, any time** (4). Small, self-contained.
2. **Red night clock** (5). Small; the panel test decides how it looks.
3. **Weather tap** (2, the weather part). Very small.
4. **Calendar** (1), with the date tap. The largest: reading Home Assistant's calendars, the choice
   of calendars per device, the month view, the day list and the details window.
5. **Event pop-ups** (3), on top of the calendar.

## Open questions

- Outlook through a published link: how long Outlook and Home Assistant take to show a new event.
  Tested with a real Outlook calendar before the docs say it works.
- How dark the red clock really is on each panel.
