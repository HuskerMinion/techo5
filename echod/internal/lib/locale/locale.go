// Package locale writes the dates and weather words the screen shows in the screen's language: the
// clock's day and date, the forecast's day names, what the sky is doing, and the time as the words
// clock style says it (clock.go). Eight languages, the ones the screen's Language setting offers;
// anything else, empty included, is English.
//
// Only those words. The rest of the screen's own text - its settings, its buttons - is English.
package locale

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// words is one language's names: days from Sunday, as time.Weekday counts, and months from January.
type words struct {
	days, shortDays     [7]string
	months, shortMonths [12]string
	sky                 map[string]string
}

var langs = map[string]*words{
	"lt": {
		days:        [7]string{"sekmadienis", "pirmadienis", "antradienis", "trečiadienis", "ketvirtadienis", "penktadienis", "šeštadienis"},
		shortDays:   [7]string{"Sk", "Pr", "An", "Tr", "Kt", "Pn", "Št"},
		months:      [12]string{"sausio", "vasario", "kovo", "balandžio", "gegužės", "birželio", "liepos", "rugpjūčio", "rugsėjo", "spalio", "lapkričio", "gruodžio"},
		shortMonths: [12]string{"saus.", "vas.", "kov.", "bal.", "geg.", "birž.", "liep.", "rugpj.", "rugs.", "spal.", "lapkr.", "gruod."},
		sky: map[string]string{
			"clear-night": "Giedra", "cloudy": "Debesuota", "exceptional": "Pavojingi orai", "fog": "Rūkas", "hail": "Kruša",
			"lightning": "Perkūnija", "lightning-rainy": "Lietus su perkūnija", "partlycloudy": "Su pragiedruliais",
			"pouring": "Liūtis", "rainy": "Lietus", "snowy": "Sniegas", "snowy-rainy": "Šlapdriba",
			"sunny": "Saulėta", "windy": "Vėjuota", "windy-variant": "Vėjuota",
		},
	},
	"ja": {
		days:        [7]string{"日曜日", "月曜日", "火曜日", "水曜日", "木曜日", "金曜日", "土曜日"},
		shortDays:   [7]string{"日", "月", "火", "水", "木", "金", "土"},
		months:      [12]string{"1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
		shortMonths: [12]string{"1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
		sky: map[string]string{
			"clear-night": "晴れ", "cloudy": "曇り", "exceptional": "荒天", "fog": "霧", "hail": "ひょう",
			"lightning": "雷", "lightning-rainy": "雷雨", "partlycloudy": "晴れ時々曇り",
			"pouring": "大雨", "rainy": "雨", "snowy": "雪", "snowy-rainy": "みぞれ",
			"sunny": "晴れ", "windy": "強風", "windy-variant": "強風",
		},
	},
	"de": {
		days:        [7]string{"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
		shortDays:   [7]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"},
		months:      [12]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"},
		shortMonths: [12]string{"Jan.", "Feb.", "März", "Apr.", "Mai", "Juni", "Juli", "Aug.", "Sep.", "Okt.", "Nov.", "Dez."},
		sky: map[string]string{
			"clear-night": "Klar", "cloudy": "Bewölkt", "exceptional": "Unwetter", "fog": "Nebel", "hail": "Hagel",
			"lightning": "Gewitter", "lightning-rainy": "Gewitter", "partlycloudy": "Teilweise bewölkt",
			"pouring": "Starkregen", "rainy": "Regen", "snowy": "Schnee", "snowy-rainy": "Schneeregen",
			"sunny": "Sonnig", "windy": "Windig", "windy-variant": "Windig",
		},
	},
	"ca": {
		days:        [7]string{"diumenge", "dilluns", "dimarts", "dimecres", "dijous", "divendres", "dissabte"},
		shortDays:   [7]string{"dg.", "dl.", "dt.", "dc.", "dj.", "dv.", "ds."},
		months:      [12]string{"gener", "febrer", "març", "abril", "maig", "juny", "juliol", "agost", "setembre", "octubre", "novembre", "desembre"},
		shortMonths: [12]string{"gen.", "febr.", "març", "abr.", "maig", "juny", "jul.", "ag.", "set.", "oct.", "nov.", "des."},
		sky: map[string]string{
			"clear-night": "Serè", "cloudy": "Ennuvolat", "exceptional": "Extrem", "fog": "Boira", "hail": "Granís",
			"lightning": "Llamps", "lightning-rainy": "Tempestes", "partlycloudy": "Parcialment ennuvolat",
			"pouring": "Pluja intensa", "rainy": "Pluja", "snowy": "Neu", "snowy-rainy": "Aiguaneu",
			"sunny": "Assolellat", "windy": "Ventós", "windy-variant": "Ventós",
		},
	},
	"ca-valencia": {
		days:        [7]string{"diumenge", "dilluns", "dimarts", "dimecres", "dijous", "divendres", "dissabte"},
		shortDays:   [7]string{"dg.", "dl.", "dt.", "dc.", "dj.", "dv.", "ds."},
		months:      [12]string{"gener", "febrer", "març", "abril", "maig", "juny", "juliol", "agost", "setembre", "octubre", "novembre", "desembre"},
		shortMonths: [12]string{"gen.", "febr.", "març", "abr.", "maig", "juny", "jul.", "ag.", "set.", "oct.", "nov.", "des."},
		sky: map[string]string{
			"clear-night": "Serè", "cloudy": "Ennuvolat", "exceptional": "Extrem", "fog": "Boira", "hail": "Granís",
			"lightning": "Llamps", "lightning-rainy": "Tempestes", "partlycloudy": "Parcialment ennuvolat",
			"pouring": "Pluja intensa", "rainy": "Pluja", "snowy": "Neu", "snowy-rainy": "Aiguaneu",
			"sunny": "Assolellat", "windy": "Ventós", "windy-variant": "Ventós",
		},
	},
	"es": {
		days:        [7]string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"},
		shortDays:   [7]string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"},
		months:      [12]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
		shortMonths: [12]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sept", "oct", "nov", "dic"},
		sky: map[string]string{
			"clear-night": "Despejado", "cloudy": "Nublado", "exceptional": "Extremo", "fog": "Niebla", "hail": "Granizo",
			"lightning": "Relámpagos", "lightning-rainy": "Tormentas", "partlycloudy": "Parcialmente nublado",
			"pouring": "Lluvia intensa", "rainy": "Lluvia", "snowy": "Nieve", "snowy-rainy": "Aguanieve",
			"sunny": "Soleado", "windy": "Ventoso", "windy-variant": "Ventoso",
		},
	},
	"fr": {
		days:        [7]string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"},
		shortDays:   [7]string{"dim.", "lun.", "mar.", "mer.", "jeu.", "ven.", "sam."},
		months:      [12]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"},
		shortMonths: [12]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."},
		sky: map[string]string{
			"clear-night": "Dégagé", "cloudy": "Nuageux", "exceptional": "Extrême", "fog": "Brouillard", "hail": "Grêle",
			"lightning": "Éclairs", "lightning-rainy": "Orages", "partlycloudy": "Partiellement nuageux",
			"pouring": "Pluie forte", "rainy": "Pluie", "snowy": "Neige", "snowy-rainy": "Neige fondue",
			"sunny": "Ensoleillé", "windy": "Venteux", "windy-variant": "Venteux",
		},
	},
	"gl": {
		days:        [7]string{"domingo", "luns", "martes", "mércores", "xoves", "venres", "sábado"},
		shortDays:   [7]string{"dom", "lun", "mar", "mér", "xov", "ven", "sáb"},
		months:      [12]string{"xaneiro", "febreiro", "marzo", "abril", "maio", "xuño", "xullo", "agosto", "setembro", "outubro", "novembro", "decembro"},
		shortMonths: [12]string{"xan", "feb", "mar", "abr", "maio", "xuñ", "xul", "ago", "set", "out", "nov", "dec"},
		sky: map[string]string{
			"clear-night": "Despexado", "cloudy": "Anubrado", "exceptional": "Extremo", "fog": "Néboa", "hail": "Sarabia",
			"lightning": "Raios", "lightning-rainy": "Treboadas", "partlycloudy": "Parcialmente anubrado",
			"pouring": "Choiva intensa", "rainy": "Choiva", "snowy": "Neve", "snowy-rainy": "Auganeve",
			"sunny": "Soleado", "windy": "Ventoso", "windy-variant": "Ventoso",
		},
	},
	"it": {
		days:        [7]string{"domenica", "lunedì", "martedì", "mercoledì", "giovedì", "venerdì", "sabato"},
		shortDays:   [7]string{"dom", "lun", "mar", "mer", "gio", "ven", "sab"},
		months:      [12]string{"gennaio", "febbraio", "marzo", "aprile", "maggio", "giugno", "luglio", "agosto", "settembre", "ottobre", "novembre", "dicembre"},
		shortMonths: [12]string{"gen", "feb", "mar", "apr", "mag", "giu", "lug", "ago", "set", "ott", "nov", "dic"},
		sky: map[string]string{
			"clear-night": "Sereno", "cloudy": "Nuvoloso", "exceptional": "Estremo", "fog": "Nebbia", "hail": "Grandine",
			"lightning": "Fulmini", "lightning-rainy": "Temporali", "partlycloudy": "Parzialmente nuvoloso",
			"pouring": "Pioggia forte", "rainy": "Pioggia", "snowy": "Neve", "snowy-rainy": "Nevischio",
			"sunny": "Soleggiato", "windy": "Ventoso", "windy-variant": "Ventoso",
		},
	},
	"ro": {
		days:        [7]string{"duminică", "luni", "marți", "miercuri", "joi", "vineri", "sâmbătă"},
		shortDays:   [7]string{"dum.", "lun.", "mar.", "mie.", "joi", "vin.", "sâm."},
		months:      [12]string{"ianuarie", "februarie", "martie", "aprilie", "mai", "iunie", "iulie", "august", "septembrie", "octombrie", "noiembrie", "decembrie"},
		shortMonths: [12]string{"ian.", "feb.", "mar.", "apr.", "mai", "iun.", "iul.", "aug.", "sept.", "oct.", "nov.", "dec."},
		sky: map[string]string{
			"clear-night": "Senin", "cloudy": "Înnorat", "exceptional": "Extrem", "fog": "Ceață", "hail": "Grindină",
			"lightning": "Fulgere", "lightning-rainy": "Furtuni", "partlycloudy": "Parțial înnorat",
			"pouring": "Ploaie torențială", "rainy": "Ploaie", "snowy": "Ninsoare", "snowy-rainy": "Lapoviță",
			"sunny": "Însorit", "windy": "Vânt", "windy-variant": "Vânt",
		},
	},
	"nl": {
		days:        [7]string{"zondag", "maandag", "dinsdag", "woensdag", "donderdag", "vrijdag", "zaterdag"},
		shortDays:   [7]string{"zo", "ma", "di", "wo", "do", "vr", "za"},
		months:      [12]string{"januari", "februari", "maart", "april", "mei", "juni", "juli", "augustus", "september", "oktober", "november", "december"},
		shortMonths: [12]string{"jan", "feb", "mrt", "apr", "mei", "jun", "jul", "aug", "sep", "okt", "nov", "dec"},
		sky: map[string]string{
			"clear-night": "Helder", "cloudy": "Bewolkt", "exceptional": "Extreem", "fog": "Mist", "hail": "Hagel",
			"lightning": "Bliksem", "lightning-rainy": "Onweer", "partlycloudy": "Half bewolkt",
			"pouring": "Stortregen", "rainy": "Regen", "snowy": "Sneeuw", "snowy-rainy": "Natte sneeuw",
			"sunny": "Zonnig", "windy": "Winderig", "windy-variant": "Winderig",
		},
	},
	"pl": {
		// Months are in the genitive, as a date says them ("5 stycznia"); a month's own heading takes
		// the nominative from plMonths.
		days:        [7]string{"niedziela", "poniedziałek", "wtorek", "środa", "czwartek", "piątek", "sobota"},
		shortDays:   [7]string{"nd", "pn", "wt", "śr", "cz", "pt", "sb"},
		months:      [12]string{"stycznia", "lutego", "marca", "kwietnia", "maja", "czerwca", "lipca", "sierpnia", "września", "października", "listopada", "grudnia"},
		shortMonths: [12]string{"sty", "lut", "mar", "kwi", "maj", "cze", "lip", "sie", "wrz", "paź", "lis", "gru"},
		sky: map[string]string{
			"clear-night": "Bezchmurnie", "cloudy": "Pochmurno", "exceptional": "Groźna pogoda", "fog": "Mgła", "hail": "Grad",
			"lightning": "Wyładowania", "lightning-rainy": "Burza", "partlycloudy": "Częściowe zachmurzenie",
			"pouring": "Ulewa", "rainy": "Deszcz", "snowy": "Śnieg", "snowy-rainy": "Deszcz ze śniegiem",
			"sunny": "Słonecznie", "windy": "Wietrznie", "windy-variant": "Wietrznie",
		},
	},
	"pt": {
		days:        [7]string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"},
		shortDays:   [7]string{"dom", "seg", "ter", "qua", "qui", "sex", "sáb"},
		months:      [12]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"},
		shortMonths: [12]string{"jan", "fev", "mar", "abr", "mai", "jun", "jul", "ago", "set", "out", "nov", "dez"},
		sky: map[string]string{
			"clear-night": "Céu limpo", "cloudy": "Nublado", "exceptional": "Excepcional", "fog": "Neblina", "hail": "Granizo",
			"lightning": "Relâmpagos", "lightning-rainy": "Tempestade", "partlycloudy": "Parcialmente nublado",
			"pouring": "Chuva forte", "rainy": "Chuva", "snowy": "Neve", "snowy-rainy": "Chuva com neve",
			"sunny": "Ensolarado", "windy": "Ventoso", "windy-variant": "Ventoso",
		},
	},
	"ru": {
		days:        [7]string{"воскресенье", "понедельник", "вторник", "среда", "четверг", "пятница", "суббота"},
		shortDays:   [7]string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"},
		months:      [12]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"},
		shortMonths: [12]string{"янв", "фев", "мар", "апр", "мая", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"},
		sky: map[string]string{
			"clear-night": "Ясно", "cloudy": "Облачно", "exceptional": "Опасная погода", "fog": "Туман", "hail": "Град",
			"lightning": "Молния", "lightning-rainy": "Гроза", "partlycloudy": "Переменная облачность",
			"pouring": "Ливень", "rainy": "Дождь", "snowy": "Снег", "snowy-rainy": "Мокрый снег",
			"sunny": "Солнечно", "windy": "Ветрено", "windy-variant": "Ветрено",
		},
	},
	"tr": {
		days:        [7]string{"Pazar", "Pazartesi", "Salı", "Çarşamba", "Perşembe", "Cuma", "Cumartesi"},
		shortDays:   [7]string{"Paz", "Pzt", "Sal", "Çar", "Per", "Cum", "Cmt"},
		months:      [12]string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"},
		shortMonths: [12]string{"Oca", "Şub", "Mar", "Nis", "May", "Haz", "Tem", "Ağu", "Eyl", "Eki", "Kas", "Ara"},
		sky: map[string]string{
			"clear-night": "Açık", "cloudy": "Bulutlu", "exceptional": "Şiddetli", "fog": "Sisli", "hail": "Dolu",
			"lightning": "Şimşek", "lightning-rainy": "Fırtına", "partlycloudy": "Parçalı bulutlu",
			"pouring": "Şiddetli yağmur", "rainy": "Yağmurlu", "snowy": "Karlı", "snowy-rainy": "Karla karışık yağmur",
			"sunny": "Güneşli", "windy": "Rüzgârlı", "windy-variant": "Rüzgârlı",
		},
	},
}

// ltMonths are the nominative Lithuanian month headings; dates use the genitive.
var ltMonths = [12]string{"sausis", "vasaris", "kovas", "balandis", "gegužė", "birželis", "liepa", "rugpjūtis", "rugsėjis", "spalis", "lapkritis", "gruodis"}

// plMonths are the Polish months on their own, as a calendar heads one: a date says "5 stycznia",
// but the month is "Styczeń 2026".
var plMonths = [12]string{"styczeń", "luty", "marzec", "kwiecień", "maj", "czerwiec", "lipiec", "sierpień", "wrzesień", "październik", "listopad", "grudzień"}

// Russian headings say "Январь 2026", while a date says "5 января".
var ruMonths = [12]string{"январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь"}

// phrases are the few words written beside a date: today, as the forecast heads its first day, and
// the next alarm after the clock's date.
//
// And the words of the clock styles that list a day: the Agenda's (today, tomorrow, an event under way
// or all day, a calendar with nothing on it) and the World clock's (a place a day ahead or behind).
var phrases = map[string]map[string]string{
	"lt": {"here": "Čia", "today": "Šiandien", "alarm": "Žadintuvas", "snoozed": "Atidėta iki", "tomorrow": "Rytoj", "yesterday": "Vakar",
		"now": "Dabar", "allday": "Visą dieną", "nothing": "Kalendoriuje nėra įvykių", "nothingtoday": "Šiandien nėra įvykių",
		"nothingelse": "Šiandien daugiau nieko", "upcoming": "ARTIMIAUSI", "nothingsoon": "Nieko nenumatyta"},
	"ja": {"here": "現在地", "today": "今日", "alarm": "アラーム", "snoozed": "スヌーズ終了", "tomorrow": "明日", "yesterday": "昨日",
		"now": "現在", "allday": "終日", "nothing": "予定はありません", "nothingtoday": "今日の予定はありません",
		"nothingelse": "今日の予定は以上です", "upcoming": "今後の予定", "nothingsoon": "今後の予定はありません"},
	"de": {"here": "Hier", "today": "Heute", "alarm": "Wecker", "snoozed": "Schlummern bis", "tomorrow": "Morgen", "yesterday": "Gestern",
		"now": "Jetzt", "allday": "Ganztägig", "nothing": "Keine Termine", "nothingtoday": "Heute nichts",
		"nothingelse": "Heute nichts mehr", "upcoming": "DEMNÄCHST", "nothingsoon": "Nichts geplant"},
	"ca": {"here": "Aquí", "today": "Avui", "alarm": "Alarma", "snoozed": "Posposada fins a les", "tomorrow": "Demà", "yesterday": "Ahir",
		"now": "Ara", "allday": "Tot el dia", "nothing": "Res al calendari", "nothingtoday": "Res avui",
		"nothingelse": "Res més avui", "upcoming": "PRÒXIMS", "nothingsoon": "Res previst"},
	"ca-valencia": {"here": "Ací", "today": "Hui", "alarm": "Alarma", "snoozed": "Posposada fins a les", "tomorrow": "Demà", "yesterday": "Ahir",
		"now": "Ara", "allday": "Tot el dia", "nothing": "Res en el calendari", "nothingtoday": "Res hui",
		"nothingelse": "Res més hui", "upcoming": "PRÒXIMS", "nothingsoon": "Res previst"},
	"es": {"here": "Aquí", "today": "Hoy", "alarm": "Alarma", "snoozed": "Pospuesta hasta", "tomorrow": "Mañana", "yesterday": "Ayer",
		"now": "Ahora", "allday": "Todo el día", "nothing": "Nada en el calendario", "nothingtoday": "Nada hoy",
		"nothingelse": "Nada más hoy", "upcoming": "PRÓXIMOS", "nothingsoon": "Nada próximo"},
	"fr": {"here": "Ici", "today": "Aujourd'hui", "alarm": "Réveil", "snoozed": "Reporté à", "tomorrow": "Demain", "yesterday": "Hier",
		"now": "Maintenant", "allday": "Toute la journée", "nothing": "Rien au calendrier",
		"nothingtoday": "Rien aujourd'hui", "nothingelse": "Plus rien aujourd'hui", "upcoming": "À VENIR", "nothingsoon": "Rien de prévu"},
	"gl": {"here": "Aquí", "today": "Hoxe", "alarm": "Alarma", "snoozed": "Aprazada ata as", "tomorrow": "Mañá", "yesterday": "Onte",
		"now": "Agora", "allday": "Todo o día", "nothing": "Nada no calendario", "nothingtoday": "Nada hoxe",
		"nothingelse": "Nada máis hoxe", "upcoming": "PRÓXIMOS", "nothingsoon": "Nada próximo"},
	"ro": {"here": "Aici", "today": "Azi", "alarm": "Alarmă", "snoozed": "Amânată până la", "tomorrow": "Mâine", "yesterday": "Ieri",
		"now": "Acum", "allday": "Toată ziua", "nothing": "Nimic în calendar", "nothingtoday": "Nimic azi",
		"nothingelse": "Nimic altceva azi", "upcoming": "URMEAZĂ", "nothingsoon": "Nimic programat"},
	"it": {"here": "Qui", "today": "Oggi", "alarm": "Sveglia", "snoozed": "Posticipata alle", "tomorrow": "Domani", "yesterday": "Ieri",
		"now": "Ora", "allday": "Tutto il giorno", "nothing": "Niente in calendario", "nothingtoday": "Niente oggi",
		"nothingelse": "Nient'altro oggi", "upcoming": "PROSSIMI", "nothingsoon": "Niente in programma"},
	"nl": {"here": "Hier", "today": "Vandaag", "alarm": "Wekker", "snoozed": "Sluimeren tot", "tomorrow": "Morgen", "yesterday": "Gisteren",
		"now": "Nu", "allday": "Hele dag", "nothing": "Niets in de agenda", "nothingtoday": "Niets vandaag",
		"nothingelse": "Verder niets vandaag", "upcoming": "BINNENKORT", "nothingsoon": "Niets gepland"},
	"pl": {"here": "Tutaj", "today": "Dziś", "alarm": "Alarm", "snoozed": "Drzemka do", "tomorrow": "Jutro", "yesterday": "Wczoraj",
		"now": "Teraz", "allday": "Cały dzień", "nothing": "Kalendarz jest pusty", "nothingtoday": "Dziś nic",
		"nothingelse": "Dziś nic więcej", "upcoming": "WKRÓTCE", "nothingsoon": "Nic w planach"},
	"pt": {"here": "Aqui", "today": "Hoje", "alarm": "Alarme", "snoozed": "Adiado até", "tomorrow": "Amanhã", "yesterday": "Ontem",
		"now": "Agora", "allday": "Dia inteiro", "nothing": "Nada na agenda", "nothingtoday": "Nada hoje",
		"nothingelse": "Nada mais hoje", "upcoming": "PRÓXIMOS", "nothingsoon": "Nada previsto"},
	"ru": {"here": "Здесь", "today": "Сегодня", "alarm": "Будильник", "snoozed": "Отложен до", "tomorrow": "Завтра", "yesterday": "Вчера",
		"now": "Сейчас", "allday": "Весь день", "nothing": "В календаре пусто", "nothingtoday": "Сегодня ничего",
		"nothingelse": "Больше ничего сегодня", "upcoming": "СКОРО", "nothingsoon": "Ничего не запланировано"},
	"tr": {"here": "Burada", "today": "Bugün", "alarm": "Alarm", "snoozed": "Ertelendi", "tomorrow": "Yarın", "yesterday": "Dün",
		"now": "Şimdi", "allday": "Tüm gün", "nothing": "Takvimde bir şey yok", "nothingtoday": "Bugün bir şey yok",
		"nothingelse": "Bugün başka bir şey yok", "upcoming": "YAKLAŞAN", "nothingsoon": "Yaklaşan bir şey yok"},
}

// Here is the World clock's own place.
func Here(lang string) string { return phrase(lang, "here", "Here") }

// Tomorrow and Yesterday are the days either side of today, as a list or a place's clock names them.
func Tomorrow(lang string) string  { return phrase(lang, "tomorrow", "Tomorrow") }
func Yesterday(lang string) string { return phrase(lang, "yesterday", "Yesterday") }

// Now is an event under way; AllDay one that has no time.
func Now(lang string) string    { return phrase(lang, "now", "Now") }
func AllDay(lang string) string { return phrase(lang, "allday", "All day") }

// NothingOn is a calendar with nothing coming; NothingToday a day with nothing on it, and NothingElse
// one whose events are over.
func NothingOn(lang string) string    { return phrase(lang, "nothing", "Nothing on the calendar") }
func NothingToday(lang string) string { return phrase(lang, "nothingtoday", "Nothing today") }
func NothingElse(lang string) string  { return phrase(lang, "nothingelse", "Nothing else today") }

// Upcoming heads the Dashboard style's list of events; NothingSoon is that list with nothing in it.
func Upcoming(lang string) string    { return phrase(lang, "upcoming", "NEXT") }
func NothingSoon(lang string) string { return phrase(lang, "nothingsoon", "Nothing coming up") }

// Today is "Today", as the forecast heads its first day.
func Today(lang string) string { return phrase(lang, "today", "Today") }

// Alarm is "Alarm", and snoozed "Snoozed until", before the next alarm's time after the clock's date.
func Alarm(lang string, snoozed bool) string {
	if snoozed {
		return phrase(lang, "snoozed", "Snoozed until")
	}
	return phrase(lang, "alarm", "Alarm")
}

func phrase(lang, key, english string) string {
	return translated(lang, key, phrases, english)
}

// english is the condition words where Home Assistant's own word will not do as it is.
var english = map[string]string{
	"clear-night": "Clear", "partlycloudy": "Partly cloudy", "lightning-rainy": "Thunderstorms",
	"snowy-rainy": "Sleet", "exceptional": "Severe", "windy-variant": "Windy",
}

// up gives a line its capital, as the start of a line on a screen has one in every language here.
func up(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return strings.ToUpper(string(r)) + s[n:]
}

func day(t time.Time) string { return strconv.Itoa(t.Day()) }

// MonthYear is a calendar's month heading in the screen language.
func MonthYear(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("2006年1月")
	}
	if lang == "lt" {
		return strconv.Itoa(t.Year()) + " m. " + ltMonths[t.Month()-1]
	}
	if lang == "pl" {
		return up(plMonths[t.Month()-1]) + " " + strconv.Itoa(t.Year())
	}
	if lang == "ru" {
		return up(ruMonths[t.Month()-1]) + " " + strconv.Itoa(t.Year())
	}
	if w, ok := langs[lang]; ok {
		return up(w.months[t.Month()-1]) + " " + strconv.Itoa(t.Year())
	}
	return t.Format("January 2006")
}

// ShortMonthYear is MonthYear where there is less room: "Oct 2026", "Okt. 2026".
func ShortMonthYear(t time.Time, lang string) string {
	if lang == "lt" {
		return strconv.Itoa(t.Year()) + " m. " + langs["lt"].shortMonths[t.Month()-1]
	}
	if lang == "ja" {
		return t.Format("2006年1月")
	}
	if w, ok := langs[lang]; ok {
		return up(w.shortMonths[t.Month()-1]) + " " + strconv.Itoa(t.Year())
	}
	return t.Format("Jan 2006")
}

// LongDate is the clock's date: "Monday, January 2", "Montag, 2. Januar", "Lunes, 2 de enero",
// "Lundi 2 janvier", "Lunedì 2 gennaio", "Maandag 2 januari", "Понедельник, 2 января",
// "Segunda-feira, 2 de janeiro".
func LongDate(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("1月2日") + "（" + langs["ja"].days[t.Weekday()] + "）"
	}
	w, ok := langs[lang]
	if !ok {
		return t.Format("Monday, January 2")
	}
	d, m := w.days[t.Weekday()], w.months[t.Month()-1]
	switch lang {
	case "lt":
		return up(d) + ", " + m + " " + day(t) + " d."
	case "de":
		return up(d) + ", " + day(t) + ". " + m
	case "ca", "ca-valencia":
		return up(d) + ", " + day(t) + " " + of(m)
	case "es", "gl", "pt":
		return up(d) + ", " + day(t) + " de " + m
	case "pl", "ro", "ru", "tr":
		return up(d) + ", " + day(t) + " " + m
	}
	return up(d) + " " + day(t) + " " + m
}

// ShortDate is the date where there is less room: "Mon, Jan 2", "Mo., 2. Jan.", "Lun, 2 ene".
func ShortDate(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("1/2") + "（" + langs["ja"].shortDays[t.Weekday()] + "）"
	}
	w, ok := langs[lang]
	if !ok {
		return t.Format("Mon, Jan 2")
	}
	d, m := w.shortDays[t.Weekday()], w.shortMonths[t.Month()-1]
	switch lang {
	case "lt":
		return up(d) + ", " + m + " " + day(t) + " d."
	case "de":
		return up(d) + "., " + day(t) + ". " + m
	case "ca", "ca-valencia", "es", "gl", "pl", "pt", "ro", "ru", "tr":
		return up(d) + ", " + day(t) + " " + m
	}
	return up(d) + " " + day(t) + " " + m
}

// Weekday is the day's name on its own: "Monday", "Montag", "Lunes".
func Weekday(t time.Time, lang string) string {
	if w, ok := langs[lang]; ok {
		return up(w.days[t.Weekday()])
	}
	return t.Format("Monday")
}

// ShortWeekday is the day's name where a forecast has a column for each: "Mon", "Mo", "Lun".
func ShortWeekday(t time.Time, lang string) string {
	if w, ok := langs[lang]; ok {
		return up(w.shortDays[t.Weekday()])
	}
	return t.Format("Mon")
}

// MonthDay is the date without the day's name: "January 2", "2. Januar", "2 de enero".
func MonthDay(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("1月2日")
	}
	w, ok := langs[lang]
	if !ok {
		return t.Format("January 2")
	}
	m := w.months[t.Month()-1]
	switch lang {
	case "lt":
		return m + " " + day(t) + " d."
	case "de":
		return day(t) + ". " + m
	case "ca", "ca-valencia":
		return day(t) + " " + of(m)
	case "es", "gl", "pt":
		return day(t) + " de " + m
	}
	return day(t) + " " + m
}

// ShortMonthDay is the date where there is little room, without the day's name: "Jan 2", "2. Jan.",
// "2 ene".
func ShortMonthDay(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("1/2")
	}
	w, ok := langs[lang]
	if !ok {
		return t.Format("Jan 2")
	}
	m := w.shortMonths[t.Month()-1]
	if lang == "lt" {
		return m + " " + day(t) + " d."
	}
	if lang == "de" {
		return day(t) + ". " + m
	}
	return day(t) + " " + m
}

// PhotoDate is the day a photo was taken, with its year: "January 2, 2019", "2. Januar 2019",
// "2 de enero de 2019", "2 января 2019".
func PhotoDate(t time.Time, lang string) string {
	if lang == "ja" {
		return t.Format("2006年1月2日")
	}
	y := strconv.Itoa(t.Year())
	if lang == "lt" {
		return y + " m. " + MonthDay(t, lang)
	}
	if _, ok := langs[lang]; !ok {
		return MonthDay(t, lang) + ", " + y
	}
	if lang == "ca" || lang == "ca-valencia" || lang == "es" || lang == "gl" || lang == "pt" {
		return MonthDay(t, lang) + " de " + y
	}
	return MonthDay(t, lang) + " " + y
}

// of is a month with the Catalan "de" before it, which an apostrophe joins to a vowel: "de gener",
// "d'abril".
func of(m string) string {
	if strings.ContainsRune("aeiou", rune(m[0])) {
		return "d'" + m
	}
	return "de " + m
}

// DayAndNumber is the shortest date, a day's name and its number: "Mon 2", "Mo 2", "Lun 2".
func DayAndNumber(t time.Time, lang string) string {
	if lang == "ja" {
		return day(t) + "日（" + ShortWeekday(t, lang) + "）"
	}
	return ShortWeekday(t, lang) + " " + day(t)
}

// Sky is Home Assistant's weather condition in words: "partlycloudy" is "Partly cloudy", or
// "Parzialmente nuvoloso". Nothing for no reading, and Home Assistant's own word, capitalized, for one
// these do not name.
func Sky(cond, lang string) string {
	switch cond {
	case "", "unknown", "unavailable":
		return ""
	case "partlycloudy-night":
		// The device's own night form of partly cloudy (home.PartlyCloudyNight): a moon behind the
		// cloud rather than a sun, and the same words.
		cond = "partlycloudy"
	}
	if w, ok := langs[lang]; ok {
		if s, ok := w.sky[cond]; ok {
			return s
		}
	}
	if s, ok := english[cond]; ok {
		return s
	}
	// "sunny", "cloudy", "rainy", "pouring", "fog", "hail", "snowy", "windy", "lightning"…, and an
	// integration's own condition in words: "heavy_rain" as "Heavy rain".
	return up(strings.ReplaceAll(cond, "_", " "))
}

// WeatherTemperature localizes the decimal separator in the already formatted clock weather reading.
// Keep canonical numbers and API values unchanged.
func WeatherTemperature(value, lang string) string {
	if lang == "lt" {
		return strings.ReplaceAll(value, ".", ",")
	}
	return value
}

// Upper is s in capitals as lang writes them. Turkish capitalizes i as a dotted İ (and ı as I), which
// strings.ToUpper does not know: "Pazartesi" is PAZARTESİ, not PAZARTESI.
func Upper(lang, s string) string {
	if lang == "tr" {
		return strings.ToUpperSpecial(unicode.TurkishCase, s)
	}
	return strings.ToUpper(s)
}

// UpperRune is Upper for one letter.
func UpperRune(lang string, r rune) rune {
	if lang == "tr" {
		return unicode.TurkishCase.ToUpper(r)
	}
	return unicode.ToUpper(r)
}

// OnThisDay is the heading for an "On this day" memories collage in lang.
func OnThisDay(lang string) string {
	switch lang {
	case "lt":
		return "Šią dieną"
	case "pt":
		return "Neste dia"
	case "ru":
		return "В этот день"
	}
	return Text(lang, "ui_on_this_day")
}

// YearsAgo formats how many years ago a memory photo was taken ("1 year ago", "8 years ago")
// following each language's plural rules.
func YearsAgo(lang string, years int) string {
	if years < 1 {
		return ""
	}
	// A line of its own under the photo's date, so it starts with a capital where the language has them.
	s := yearsAgo(lang, years)
	if r, n := utf8.DecodeRuneInString(s); n > 0 {
		s = string(unicode.ToUpper(r)) + s[n:]
	}
	return s
}

func yearsAgo(lang string, years int) string {
	switch lang {
	case "lt":
		if years%10 == 0 || (years%100 >= 11 && years%100 <= 19) {
			return fmt.Sprintf("prieš %d metų", years)
		}
		return fmt.Sprintf("prieš %d metus", years)
	case "ca", "ca-valencia":
		if years == 1 {
			return "fa 1 any"
		}
		return fmt.Sprintf("fa %d anys", years)
	case "de":
		if years == 1 {
			return "vor 1 Jahr"
		}
		return fmt.Sprintf("vor %d Jahren", years)
	case "es":
		if years == 1 {
			return "hace 1 año"
		}
		return fmt.Sprintf("hace %d años", years)
	case "fr":
		if years == 1 {
			return "il y a 1 an"
		}
		return fmt.Sprintf("il y a %d ans", years)
	case "gl":
		if years == 1 {
			return "hai 1 ano"
		}
		return fmt.Sprintf("hai %d anos", years)
	case "it":
		if years == 1 {
			return "1 anno fa"
		}
		return fmt.Sprintf("%d anni fa", years)
	case "ja":
		return fmt.Sprintf("%d年前", years)
	case "nl":
		return fmt.Sprintf("%d jaar geleden", years)
	case "pl":
		if years == 1 {
			return "1 rok temu"
		}
		if years%10 >= 2 && years%10 <= 4 && (years%100 < 12 || years%100 > 14) {
			return fmt.Sprintf("%d lata temu", years)
		}
		return fmt.Sprintf("%d lat temu", years)
	case "pt":
		if years == 1 {
			return "há 1 ano"
		}
		return fmt.Sprintf("há %d anos", years)
	case "ro":
		if years == 1 {
			return "acum 1 an"
		}
		if years%100 >= 1 && years%100 <= 19 {
			return fmt.Sprintf("acum %d ani", years)
		}
		return fmt.Sprintf("acum %d de ani", years)
	case "ru":
		if years%10 == 1 && years%100 != 11 {
			return fmt.Sprintf("%d год назад", years)
		}
		if years%10 >= 2 && years%10 <= 4 && (years%100 < 12 || years%100 > 14) {
			return fmt.Sprintf("%d года назад", years)
		}
		return fmt.Sprintf("%d лет назад", years)
	case "tr":
		return fmt.Sprintf("%d yıl önce", years)
	default:
		if years == 1 {
			return "1 year ago"
		}
		return fmt.Sprintf("%d years ago", years)
	}
}
