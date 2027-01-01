//go:build !dot

package display

import (
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// optionLabel is an option's label in the screen's language (locale.OptionLabel).
func optionLabel(english string) string { return locale.OptionLabel(screenLang(), english) }

// weekdayInitials are the day chips' letters, Sunday first, in the screen's language.
func weekdayInitials() []string {
	if days := strings.Fields(tr("weekday_initials")); len(days) == 7 {
		return days
	}
	return []string{"S", "M", "T", "W", "T", "F", "S"}
}

func builtinOptionRow(id string) bool {
	switch id {
	case "photoevery", "clocktap", "alarmwords", "alarmrise", "clock", "clockpos", "weatherpos", "datecolor", "glancesize", "glancemusic", "camtime", "camfit", "cambands", "camshade", "answertime", "idledim", "timerstyle", "callring", "alarmsound", "turnstyle", "musicstrip", "atnight", "nightstyle", "radarsrc", "output", "cal_open", "cal_opens_on", "cal_dashboard_events", "cal_next_up_within", "cal_month_details", "cal_chip_size", "calpopallday", "calpopwhen",
		"skin", "weather", "callscreen", "waketone", "updates":
		return true
	}
	return false
}

func pickerFor(id string, sv sheetView) (pickerView, bool) {
	p, ok := pickerForRaw(id, sv)
	if builtinOptionRow(id) {
		opts := make([]string, len(p.opts))
		for i, label := range p.opts {
			opts[i] = optionLabel(label)
		}
		p.opts = opts
	}
	return p, ok
}
