package locale

import "fmt"

// OptionLabel is an option's English label, as the tables of config and the features give it, in
// lang: the screen and the setup page show the same words for the same choice. A label it does not know
// is given back as it is. Canonical tables and Home Assistant option values remain unchanged.
func OptionLabel(lang, english string) string {
	switch english {
	case "Nothing":
		return Text(lang, "option_nothing")
	case "Coming week":
		return Text(lang, "option_coming_week")
	case "Today only":
		return Text(lang, "option_today_only")
	case "Today or 12 hours":
		return Text(lang, "option_today_or_12_hours")
	case "3 hours":
		return Text(lang, "option_3_hours")
	case "6 hours":
		return Text(lang, "option_6_hours")
	case "12 hours":
		return Text(lang, "option_12_hours")
	case "Its words":
		return Text(lang, "option_its_words")
	case "The time and its words":
		return Text(lang, "option_the_time_and_its_words")
	case "Full at once":
		return Text(lang, "option_full_at_once")
	case "Over 30 seconds":
		return Text(lang, "option_over_30_seconds")
	case "Over 1 minute":
		return Text(lang, "option_over_1_minute")
	case "Over 2 minutes":
		return Text(lang, "option_over_2_minutes")
	case "Over 5 minutes":
		return Text(lang, "option_over_5_minutes")

	case "Bottom":
		return Text(lang, "option_bottom")
	case "Center":
		return Text(lang, "option_center")
	case "Bottom left":
		return Text(lang, "option_bottom_left")
	case "Bottom center":
		return Text(lang, "option_bottom_center")
	case "Bottom right":
		return Text(lang, "option_bottom_right")
	case "Top left":
		return Text(lang, "option_top_left")
	case "Top right":
		return Text(lang, "option_top_right")
	case "Default":
		return Text(lang, "option_default")
	case "White":
		return Text(lang, "option_white")
	case "Gold":
		return Text(lang, "option_gold")
	case "Sky":
		return Text(lang, "option_sky")
	case "Mint":
		return Text(lang, "option_mint")
	case "Rose":
		return Text(lang, "option_rose")
	case "Whole picture":
		return Text(lang, "option_whole_picture")
	case "Fill the screen":
		return Text(lang, "option_fill_the_screen")
	case "Camera's own size":
		return Text(lang, "option_camera_s_own_size")
	case "Solid":
		return Text(lang, "option_solid")
	case "Fade":
		return Text(lang, "option_fade")
	case "Light":
		return Text(lang, "option_light")
	case "Medium":
		return Text(lang, "option_medium")
	case "Strong":
		return Text(lang, "option_strong")
	case "Dim":
		return Text(lang, "option_dim")
	case "Screen off":
		return Text(lang, "option_screen_off")
	case "Night light":
		return Text(lang, "option_night_light")
	case "Night clock":
		return Text(lang, "option_night_clock")
	case "Red":
		return Text(lang, "option_red")
	case "Red LED":
		return Text(lang, "option_red_led")
	case "Full page":
		return Text(lang, "option_full_page")
	case "Strip":
		return Text(lang, "option_strip")
	case "Full":
		return Text(lang, "option_full")
	case "Simple":
		return Text(lang, "option_simple")
	case "Day":
		return Text(lang, "option_day")
	case "Week":
		return Text(lang, "option_week")
	case "Month":
		return Text(lang, "option_month")
	case "Coming up":
		return Text(lang, "option_coming_up")
	case "Automatic":
		return Text(lang, "option_automatic")
	case "Normal":
		return Text(lang, "option_normal")
	case "Small":
		return Text(lang, "ui_small")
	case "Tiny":
		return Text(lang, "ui_tiny")
	case "Never":
		return Text(lang, "option_never")
	case "Always":
		return Text(lang, "option_always")
	case "Show":
		return Text(lang, "option_show")
	case "Above the strip":
		return Text(lang, "option_above_the_strip")
	case "Hide":
		return Text(lang, "option_hide")
	case "None":
		return Text(lang, "option_none")
	case "Off":
		return Text(lang, "option_off")
	case "Instead of photos":
		return Text(lang, "option_instead_of_photos")
	case "Between photos":
		return Text(lang, "option_between_photos")
	case "On":
		return Text(lang, "option_on")
	case "Headphones":
		return Text(lang, "option_headphones")
	case "Speaker":
		return Text(lang, "option_speaker")
	case "Both":
		return Text(lang, "option_both")
	case "Silent":
		return Text(lang, "option_silent")
	case "Once":
		return Text(lang, "option_once")
	case "Every day":
		return Text(lang, "option_every_day")
	case "Weekdays":
		return Text(lang, "option_weekdays")
	case "Weekends":
		return Text(lang, "option_weekends")
	case "5 seconds":
		return Text(lang, "option_5_seconds")
	case "10 seconds":
		return Text(lang, "option_10_seconds")
	case "15 seconds":
		return Text(lang, "option_15_seconds")
	case "30 seconds":
		return Text(lang, "option_30_seconds")
	case "1 minute":
		return Text(lang, "option_1_minute")
	case "2 minutes":
		return Text(lang, "option_2_minutes")
	case "5 minutes":
		return Text(lang, "option_5_minutes")
	case "10 minutes":
		return Text(lang, "option_10_minutes")
	case "Until tapped":
		return Text(lang, "option_until_tapped")
	case "1 hour":
		return Text(lang, "option_1_hour")
	case "12-hour":
		return Text(lang, "option_12_hour")
	case "24-hour":
		return Text(lang, "option_24_hour")
	case "12-hour, no AM/PM":
		return Text(lang, "option_12_hour_no_ampm")
	case "Strip after 10 s":
		return Text(lang, "option_strip_after_10_s")
	case "Strip after 30 s":
		return Text(lang, "option_strip_after_30_s")
	case "Strip at once":
		return Text(lang, "option_strip_at_once")
	case "As it starts":
		return Text(lang, "option_as_it_starts")
	case "1 hour before":
		return Text(lang, "option_1_hour_before")
	case "In the morning":
		return Text(lang, "option_in_the_morning")
	case "Internal speaker":
		return Text(lang, "option_internal_speaker")
	case "Headphones / AUX":
		return Text(lang, "option_headphones_aux")
	case "Speaker and headphones":
		return Text(lang, "option_speaker_and_headphones")
	case "Line":
		return Text(lang, "ui_timer_style_line")
	case "Ring":
		return Text(lang, "ui_timer_style_ring")
	case "Corner":
		return Text(lang, "ui_timer_style_corner")
	case "Banner":
		return Text(lang, "ui_timer_style_banner")
	case "Big":
		return Text(lang, "ui_timer_style_big")
	case "Old phone":
		return Text(lang, "ui_call_ring_old_phone")
	case "Chime":
		return Text(lang, "ui_call_ring_chime")
	case "Chimes":
		return Text(lang, "ui_alarm_sound_chimes")
	case "Beeps":
		return Text(lang, "ui_alarm_sound_beeps")
	case "Bells":
		return Text(lang, "ui_alarm_sound_bells")
	case "Gentle":
		return Text(lang, "ui_alarm_sound_gentle")
	case "Pulse":
		return Text(lang, "ui_alarm_sound_pulse")
	case "Your own":
		return Text(lang, "ui_alarm_sound_own")

	// The weather source the device itself offers; other sources are Home Assistant's names.
	case "Full screen":
		return Text(lang, "option_full_screen")
	case "Hang-up button":
		return Text(lang, "option_hang_up_button")
	case "Hang-up button and details":
		return Text(lang, "option_hang_up_button_details")
	case "Chirp":
		return Text(lang, "option_chirp")
	case "Ding":
		return Text(lang, "option_ding")
	case "Rise":
		return Text(lang, "option_rise")
	case "Stable":
		return Text(lang, "option_stable")
	case "Dev":
		return Text(lang, "option_dev")
	case "Home Assistant forecast":
		return Text(lang, "weather_ha_forecast")
	}

	var minutes int
	if _, err := fmt.Sscanf(english, "%d minutes before", &minutes); err == nil && english == fmt.Sprintf("%d minutes before", minutes) {
		return fmt.Sprintf(Text(lang, "minutes_before"), minutes)
	}
	if _, err := fmt.Sscanf(english, "%d minutes", &minutes); err == nil && english == fmt.Sprintf("%d minutes", minutes) {
		return fmt.Sprintf(Text(lang, "ui_d_minutes"), minutes)
	}
	if _, err := fmt.Sscanf(english, "%d seconds", &minutes); err == nil && english == fmt.Sprintf("%d seconds", minutes) {
		return fmt.Sprintf(Text(lang, "seconds_option"), minutes)
	}
	return english
}
