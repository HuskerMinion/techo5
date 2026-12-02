package locale

import (
	"time"
)

// The Catalan clock says the time by quarters: the quarters count toward the next hour - "un quart
// de dues" is a quarter past one, "dos quarts de dues" is half past one, "tres quarts de dues" is
// a quarter to two. Minutes join the quarter that has just struck - "un quart i un minut de dues" -
// for ten of them; the last four before a quarter count down to it instead, "falten quatre minuts
// per dos quarts de dues". The hour itself is "en punt"; noon is "migdia" and midnight "mitjanit",
// and both take the verb, "és migdia", while the twelve hours go with their article, "són les
// tres". The parts of the day are counted by the sun the way Spanish counts them: the "matí"
// starts when the sun rises, never later than six, and the "tarda" ends when it sets, never before
// seven nor later than eight; the "vespre" holds until nine and after it the "nit", while before
// the rising the day belongs to the "matinada".

// caNumbers are the numbers Catalan counts the loose minutes with: ten after a quarter at most,
// four before the next one at most.
var caNumbers = []string{"", "un", "dos", "tres", "quatre", "cinc", "sis", "set", "vuit", "nou", "deu",
	"onze", "dotze", "tretze", "catorze"}

// caHours are the hours as Catalan says them, feminine: "són les dues", "és la una".
var caHours = []string{"", "una", "dues", "tres", "quatre", "cinc", "sis", "set", "vuit", "nou", "deu",
	"onze", "dotze"}

// caQuarters are the three quarters, named for how many of the next hour they have eaten.
var caQuarters = []string{"un quart", "dos quarts", "tres quarts"}

// caDe ties a quarter to the hour it counts toward, elided before the one: "un quart d'una".
func caDe(next int) string {
	if next == 1 {
		return "d'"
	}
	return "de"
}

// sayCatalan says the time by its quarters: "dos quarts de quatre de la tarda", "un quart i dos
// minuts de cinc del matí", "dos quarts de vuit del vespre", "falten tres minuts per les nou de la
// nit", "és migdia".
func sayCatalan(t time.Time, sun Sun) SaidTime {
	h, m := t.Hour(), t.Minute()
	switch {
	case h == 0 && m == 0:
		return SaidTime{Intro: "és", Hour: "mitjanit"}
	case h == 12 && m == 0:
		return SaidTime{Intro: "és", Hour: "migdia"}
	}
	said := h % 12
	if said == 0 {
		said = 12
	}
	next := said%12 + 1 // the hour the quarters count toward
	q, r := m/15, m%15
	s := SaidTime{}
	switch {
	case m == 0:
		s.HourFirst = true
		if said == 1 {
			s.Intro = "és la"
		} else {
			s.Intro = "són les"
		}
		s.Hour = caHours[said] + " en punt"
	case r == 0:
		// The quarter says itself with the verb: "és un quart de deu", "són dos quarts de deu".
		if q == 1 {
			s.Intro = "és"
		} else {
			s.Intro = "són"
		}
		s.Count, s.Link, s.Hour = caQuarters[q-1], caDe(next), caHours[next]
	case r <= 10 && q == 0:
		// The minutes past the hour itself, with their verb: "passen cinc minuts
		// de les nou", "passa un minut de la una".
		if r == 1 {
			s.Intro, s.Count = "passa", "un minut"
		} else {
			s.Intro, s.Count = "passen", caNumbers[r] + " minuts"
		}
		if said == 1 {
			s.Link = "de la"
		} else {
			s.Link = "de les"
		}
		s.Hour = caHours[said]
	case r <= 10:
		// Minutes joined to the quarter that has struck: "és un quart i un minut de dues".
		if q == 1 {
			s.Intro = "és"
		} else {
			s.Intro = "són"
		}
		if r == 1 {
			s.Count = caQuarters[q-1] + " i un minut"
		} else {
			s.Count = caQuarters[q-1] + " i " + caNumbers[r]
		}
		s.Link, s.Hour = caDe(next), caHours[next]
	default:
		// The last minutes before the next quarter, counted down to it: "falten quatre minuts
		// per dos quarts de dues"; when the next quarter is the hour itself, "falten dos minuts
		// per les nou" - "en punt" is the struck hour's alone, a countdown never takes it.
		left := 15 - r
		if left == 1 {
			s.Intro, s.Count = "falta", "un minut"
		} else {
			s.Intro, s.Count = "falten", caNumbers[left]+" minuts"
		}
		if q == 3 {
			if next == 1 {
				s.Link, s.Hour = "per la", "una"
			} else {
				s.Link, s.Hour = "per les", caHours[next]
			}
		} else {
			s.Link = "per " + caQuarters[q] + " " + caDe(next)
			s.Hour = caHours[next]
		}
	}
	switch {
	case h == 12:
		// Between twelve and one the hour stands on its own - "un quart d'una" needs no
		// part of the day to say which one it is, the morning's says "de la matinada".
	case h < 12:
		// The morning starts when the sun rises, but never later than six; before it, matinada.
		start := time.Date(t.Year(), t.Month(), t.Day(), 6, 0, 0, 0, t.Location())
		if sun.OK && sun.Rise.Before(start) {
			start = sun.Rise
		}
		if t.Before(start) {
			s.Period = "de la matinada"
		} else {
			s.Period = "del matí"
		}
	default:
		// The afternoon ends when the sun sets, but never before seven nor later than eight; the
		// vespre holds until nine, and after it the nit.
		vespre := time.Date(t.Year(), t.Month(), t.Day(), 19, 0, 0, 0, t.Location())
		if sun.OK && sun.Set.After(vespre) {
			vespre = sun.Set
		}
		if late := time.Date(t.Year(), t.Month(), t.Day(), 20, 0, 0, 0, t.Location()); vespre.After(late) {
			vespre = late
		}
		nit := time.Date(t.Year(), t.Month(), t.Day(), 21, 0, 0, 0, t.Location())
		switch {
		case t.Before(vespre):
			s.Period = "de la tarda"
		case t.Before(nit):
			s.Period = "del vespre"
		default:
			s.Period = "de la nit"
		}
	}
	return s
}
