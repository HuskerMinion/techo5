package addons

import (
	"slices"
	"strings"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// CapabilityLines are the keys of what each capability of the add-on API says on the consent screen,
// word for word: what the daemon lets an add-on with it do, and nothing it does not. The words are in
// the screen's catalogs (lib/locale, web_addon_cap_ and the capability), so the consent screen is in
// the page's language; the %s in two is the list of what the add-on declares, as its catalog entry
// pins it, and is never translated. Each capability has a line; a test holds every one of
// pkg/addonapi's to having one, and its key to having English words. A new capability is a line here
// and its English in lib/locale/text.go.
var CapabilityLines = map[string]string{
	addonapi.CapCommands:         "web_addon_cap_commands",
	addonapi.CapAssistant:        "web_addon_cap_assistant",
	addonapi.CapListenLonger:     "web_addon_cap_listen_longer",
	addonapi.CapEvents:           "web_addon_cap_events",
	addonapi.CapSpeak:            "web_addon_cap_speak",
	addonapi.CapSound:            "web_addon_cap_sound",
	addonapi.CapSoundTone:        "web_addon_cap_sound_tone",
	addonapi.CapVolumeSet:        "web_addon_cap_volume_set",
	addonapi.CapButtonsClaim:     "web_addon_cap_buttons_claim",
	addonapi.CapTimers:           "web_addon_cap_timers",
	addonapi.CapKeepAwake:        "web_addon_cap_keepawake",
	addonapi.CapSettings:         "web_addon_cap_settings",
	addonapi.CapEntities:         "web_addon_cap_entities",
	addonapi.CapMedia:            "web_addon_cap_media",
	addonapi.CapRadioControl:     "web_addon_cap_radio_control",
	addonapi.CapAudioPlay:        "web_addon_cap_audio_play",
	addonapi.CapNowPlaying:       "web_addon_cap_nowplaying",
	addonapi.CapScreen:           "web_addon_cap_screen",
	addonapi.CapScreenHold:       "web_addon_cap_screen_hold",
	addonapi.CapScreenFull:       "web_addon_cap_screen_full",
	addonapi.CapScreenFace:       "web_addon_cap_screen_face",
	addonapi.CapScreenStandIn:    "web_addon_cap_screen_standin",
	addonapi.CapPanel:            "web_addon_cap_panel",
	addonapi.CapVideoStream:      "web_addon_cap_video_stream",
	addonapi.CapTurnStyle:        "web_addon_cap_turn_style",
	addonapi.CapScreenSkin:       "web_addon_cap_screen_skin",
	addonapi.CapVoiceEvents:      "web_addon_cap_voice_events",
	addonapi.CapVoiceTranscripts: "web_addon_cap_voice_transcripts",
	addonapi.CapAnswerEntities:   "web_addon_cap_answer_entities",
	addonapi.CapAnswerControl:    "web_addon_cap_answer_control",
	addonapi.CapMicListen:        "web_addon_cap_mic_listen",
	addonapi.CapWakeDetect:       "web_addon_cap_wake_detect",
	addonapi.CapTalk:             "web_addon_cap_talk",
	addonapi.CapBLEConnect:       "web_addon_cap_ble_connect",
	addonapi.CapHARead:           "web_addon_cap_ha_read",
	addonapi.CapHACall:           "web_addon_cap_ha_call",
	addonapi.CapLibraryRead:      "web_addon_cap_library_read",
	addonapi.CapCameraView:       "web_addon_cap_camera_view",
	addonapi.CapButtons:          "web_addon_cap_buttons",
	addonapi.CapDeviceState:      "web_addon_cap_device_state",
	addonapi.CapAlarmsRead:       "web_addon_cap_alarms_read",
	addonapi.CapWeatherRead:      "web_addon_cap_weather_read",
	addonapi.CapCalendarRead:     "web_addon_cap_calendar_read",
	addonapi.CapSoundUpload:      "web_addon_cap_sound_upload",
}

// ordinaryCapabilities are the capabilities whose consent line is not in bold. An update that adds only
// these, commands, entities or Home Assistant reads may be agreed to from Home Assistant (updateSummary).
//
// Every other capability is in bold on the setup page, as running as root is, and is agreed to only
// there: what it lets an add-on have reaches past the device (the words said to it, and the rest of the
// home through Home Assistant, or the AI service the assistant uses) or locks the device's screen, and the owner should not pass over it. The
// list names the ordinary ones, so a new capability is bold until somebody decides that it is not.
var ordinaryCapabilities = []string{
	addonapi.CapCommands,
	addonapi.CapEvents,
	addonapi.CapSpeak,
	addonapi.CapSound,
	addonapi.CapSoundTone,
	addonapi.CapVolumeSet,
	addonapi.CapButtonsClaim,
	addonapi.CapTimers,
	addonapi.CapKeepAwake,
	addonapi.CapSettings,
	addonapi.CapEntities,
	addonapi.CapMedia,
	addonapi.CapRadioControl,
	addonapi.CapAudioPlay,
	addonapi.CapNowPlaying,
	addonapi.CapScreen,
	addonapi.CapScreenFull,
	addonapi.CapScreenFace,
	addonapi.CapScreenStandIn,
	addonapi.CapVideoStream,
	addonapi.CapTurnStyle,
	addonapi.CapScreenSkin,
	addonapi.CapVoiceEvents,
	addonapi.CapButtons,
	addonapi.CapDeviceState,
	addonapi.CapAlarmsRead,
	addonapi.CapWeatherRead,
	addonapi.CapCalendarRead,
	addonapi.CapSoundUpload,
}

// OrdinaryCapability is whether a capability's consent line is an ordinary one, not in bold.
func OrdinaryCapability(c string) bool { return slices.Contains(ordinaryCapabilities, c) }

// summaryWords is what an update asks for beyond the version installed, as Home Assistant's summary says
// it when Install there agrees to it: a capability in the words of its consent line, never only its
// name, and anything else as catalog.Asks.More words it. The commands and entities capabilities are left
// out, as each command and entity is named on its own.
func summaryWords(more []string) []string {
	out := make([]string, 0, len(more))
	for _, m := range more {
		c, ok := strings.CutPrefix(m, "the ")
		c, isCap := strings.CutSuffix(c, " capability")
		key, known := CapabilityLines[c]
		switch {
		case !ok || !isCap || !known:
			out = append(out, m)
		case c == addonapi.CapCommands || c == addonapi.CapEntities:
		default:
			line := []rune(strings.TrimRight(locale.Text("en", key), "."))
			line[0] = unicode.ToLower(line[0])
			out = append(out, string(line))
		}
	}
	return out
}
