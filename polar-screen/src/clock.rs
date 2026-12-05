//! The local time as the clock page words it. The zone comes from TZ.

pub struct Now {
    pub time: String,
    pub date: String,
}

/// From Sunday and from January, English then Italian.
const DAYS: [[&str; 7]; 2] = [
    ["SUNDAY", "MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY"],
    ["DOMENICA", "LUNEDÌ", "MARTEDÌ", "MERCOLEDÌ", "GIOVEDÌ", "VENERDÌ", "SABATO"],
];
const MONTHS: [[&str; 12]; 2] = [
    [
        "JANUARY", "FEBRUARY", "MARCH", "APRIL", "MAY", "JUNE", "JULY", "AUGUST", "SEPTEMBER",
        "OCTOBER", "NOVEMBER", "DECEMBER",
    ],
    [
        "GENNAIO", "FEBBRAIO", "MARZO", "APRILE", "MAGGIO", "GIUGNO", "LUGLIO", "AGOSTO",
        "SETTEMBRE", "OTTOBRE", "NOVEMBRE", "DICEMBRE",
    ],
];

pub fn now(italian: bool) -> Now {
    // SAFETY: localtime_r fills the structure given to it.
    let local = unsafe {
        let mut now = 0;
        libc::time(&mut now);
        let mut local: libc::tm = std::mem::zeroed();
        libc::localtime_r(&now, &mut local);
        local
    };
    let language = usize::from(italian);
    Now {
        time: format!("{:02}:{:02}", local.tm_hour, local.tm_min),
        date: format!(
            "{} {} {}",
            DAYS[language][local.tm_wday as usize], local.tm_mday, MONTHS[language][local.tm_mon as usize]
        ),
    }
}
