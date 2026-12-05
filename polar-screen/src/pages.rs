//! The daemon's page message (ringing, reminder, music, weather), put on the screen, and the buttons
//! of those pages as commands.

use slint::{ModelRc, VecModel};

use crate::link::{Command, Page};
use crate::{Day, Main, MusicInfo, RingInfo, WeatherInfo};

/// From Sunday, English then Italian.
const WEEKDAYS: [[&str; 7]; 2] = [
    ["SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"],
    ["DOM", "LUN", "MAR", "MER", "GIO", "VEN", "SAB"],
];

/// A Home Assistant weather condition: the icon's name, and the words in English then Italian.
fn sky(condition: &str) -> (&'static str, [&'static str; 2]) {
    match condition {
        "sunny" => ("sun", ["Sunny", "Sereno"]),
        "clear-night" => ("moon", ["Clear night", "Notte serena"]),
        "partlycloudy" => ("partly", ["Partly cloudy", "Poco nuvoloso"]),
        "cloudy" => ("cloud", ["Cloudy", "Nuvoloso"]),
        "rainy" => ("rain", ["Rain", "Pioggia"]),
        "pouring" => ("rain", ["Heavy rain", "Pioggia forte"]),
        "lightning" | "lightning-rainy" => ("storm", ["Thunderstorm", "Temporale"]),
        "snowy" | "snowy-rainy" => ("snow", ["Snow", "Neve"]),
        "hail" => ("snow", ["Hail", "Grandine"]),
        "fog" => ("fog", ["Fog", "Nebbia"]),
        "windy" | "windy-variant" => ("wind", ["Windy", "Ventoso"]),
        _ => ("cloud", ["", ""]),
    }
}

pub fn apply(ui: &Main, page: &Page, italian: bool) {
    let language = usize::from(italian);
    ui.set_ring(match &page.ring {
        Some(ring) => RingInfo {
            shown: true,
            title: ring.title.as_str().into(),
            snoozable: ring.snoozable,
            silenced: ring.silenced,
            snooze: ring.snooze,
        },
        None => RingInfo::default(),
    });
    ui.set_reminder(page.reminder.as_str().into());
    ui.set_music(match &page.music {
        Some(music) => MusicInfo {
            shown: true,
            full: music.full,
            title: music.title.as_str().into(),
            artist: music.artist.as_str().into(),
            playing: music.playing,
        },
        None => MusicInfo::default(),
    });
    let mut days = Vec::new();
    ui.set_weather(match &page.weather {
        Some(weather) => {
            days = weather
                .days
                .iter()
                .map(|day| Day {
                    name: WEEKDAYS[language].get(day.weekday).copied().unwrap_or("").into(),
                    icon: sky(&day.condition).0.into(),
                    high: day.high.as_str().into(),
                    low: day.low.as_str().into(),
                })
                .collect();
            let (icon, words) = sky(&weather.condition);
            WeatherInfo {
                shown: true,
                icon: icon.into(),
                words: words[language].into(),
                temp: weather.temp.as_str().into(),
                humidity: weather.humidity.as_str().into(),
            }
        }
        None => WeatherInfo::default(),
    });
    ui.set_days(ModelRc::new(VecModel::from(days)));
}

/// The command a page's button means.
pub fn command(what: &str) -> Option<Command> {
    Some(match what {
        "ring_stop" => Command::RingStop,
        "ring_snooze" => Command::RingSnooze,
        "reminder_done" => Command::ReminderDone,
        "music_toggle" => Command::MusicToggle,
        "music_next" => Command::MusicNext,
        "music_previous" => Command::MusicPrevious,
        "music_end" => Command::MusicEnd,
        "weather_close" => Command::WeatherClose,
        _ => return None,
    })
}
