//! The daemon's page message (ringing, reminder, music, weather), put on the screen, and the buttons
//! of those pages as commands.

use slint::{Image, ModelRc, Rgba8Pixel, SharedPixelBuffer, VecModel};

use crate::link::{Command, Page, View};
use crate::{Day, Main, MusicInfo, RingInfo, ViewButton, ViewInfo, ViewRow, WeatherInfo};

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

/// What is kept between two page messages.
#[derive(Default)]
pub struct Pages {
    /// The entry that is up, so what has been typed is kept while it stays.
    entry: Option<(String, String, String)>,
    /// The picture on the screen: its file and number.
    picture: Option<(String, u64)>,
    /// The cover on the music page, by its number.
    cover: Option<u64>,
}

/// Reads a picture the daemon wrote: RGBA, a row after the other.
fn read_picture(file: &str, width: u32, height: u32) -> Option<Image> {
    let bytes = std::fs::read(file).ok()?;
    let mut buffer = SharedPixelBuffer::<Rgba8Pixel>::new(width, height);
    let pixels = buffer.make_mut_bytes();
    if bytes.len() < pixels.len() {
        return None;
    }
    let size = pixels.len();
    pixels.copy_from_slice(&bytes[..size]);
    Some(Image::from_rgba8(buffer))
}

impl Pages {
    fn view(&mut self, ui: &Main, view: Option<&View>) {
        let Some(view) = view else {
            self.entry = None;
            self.picture = None;
            ui.set_view(ViewInfo::default());
            ui.set_view_picture(Image::default());
            return;
        };
        if view.kind == "entry" {
            let entry = (view.title.clone(), view.note.clone(), view.keys.clone());
            if self.entry.as_ref() != Some(&entry) {
                ui.set_view_value(view.value.as_str().into());
                self.entry = Some(entry);
            }
        } else {
            self.entry = None;
        }
        let picture = (!view.image.is_empty()).then(|| (view.image.clone(), view.seq));
        if picture != self.picture {
            match picture.as_ref().and_then(|_| read_picture(&view.image, view.width, view.height)) {
                Some(image) => ui.set_view_picture(image),
                None => ui.set_view_picture(Image::default()),
            }
            self.picture = picture;
        }
        let buttons: Vec<ViewButton> = view
            .buttons
            .iter()
            .map(|b| ViewButton {
                id: b.id.as_str().into(),
                label: b.label.as_str().into(),
                style: b.style.as_str().into(),
            })
            .collect();
        ui.set_view_buttons(ModelRc::new(VecModel::from(buttons)));
        let rows: Vec<ViewRow> = view
            .rows
            .iter()
            .map(|r| ViewRow {
                id: r.id.as_str().into(),
                title: r.title.as_str().into(),
                detail: r.detail.as_str().into(),
                mark: r.mark,
            })
            .collect();
        ui.set_view_rows(ModelRc::new(VecModel::from(rows)));
        ui.set_view_modal(view.modal);
        ui.set_view(ViewInfo {
            kind: view.kind.as_str().into(),
            title: view.title.as_str().into(),
            text: view.text.as_str().into(),
            note: view.note.as_str().into(),
            keys: view.keys.as_str().into(),
            masked: view.masked,
        });
    }

    fn cover(&mut self, ui: &Main, page: &Page) {
        let music = page.music.as_ref().filter(|m| !m.art.is_empty());
        let seq = music.map(|m| m.art_seq);
        if seq != self.cover {
            let image = music.and_then(|m| read_picture(&m.art, m.art_width, m.art_height));
            ui.set_music_art(image.unwrap_or_default());
            self.cover = seq;
        }
    }

    pub fn apply(&mut self, ui: &Main, page: &Page, italian: bool) {
        self.view(ui, page.view.as_ref());
        self.cover(ui, page);
        apply(ui, page, italian);
    }
}

/// Seconds as a track's time: M:SS, or H:MM:SS.
fn clock(seconds: f32) -> slint::SharedString {
    crate::countdown(seconds.max(0.0) as u64).into()
}

fn apply(ui: &Main, page: &Page, italian: bool) {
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
            position: music.position,
            duration: music.duration,
            seekable: music.seekable,
            has_art: !music.art.is_empty(),
            elapsed: clock(music.position),
            total: clock(music.duration),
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
                open: weather.open,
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
        "music_open" => Command::MusicOpen,
        "music_close" => Command::MusicClose,
        "weather_close" => Command::WeatherClose,
        _ => return None,
    })
}
