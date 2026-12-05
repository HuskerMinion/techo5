//! The connection to the daemon: its state comes in and what the finger asks for goes out, as JSON
//! lines (echod/internal/feature/display/polar_screen.go).

use std::io::{self, ErrorKind, Read, Write};
use std::os::fd::AsRawFd;
use std::os::unix::net::UnixStream;

use serde::{Deserialize, Serialize};

const SOCKET: &str = "/run/techo5/polar.sock";

#[derive(Deserialize)]
pub struct Timer {
    pub id: String,
    pub name: String,
    pub left: u64,
    pub active: bool,
}

#[derive(Deserialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum Message {
    State(State),
    Settings(Settings),
    Page(Page),
}

#[derive(Deserialize)]
pub struct Ring {
    pub title: String,
    pub snoozable: bool,
    pub silenced: bool,
    pub snooze: i32,
}

#[derive(Deserialize)]
pub struct Music {
    pub title: String,
    pub artist: String,
    pub playing: bool,
    pub full: bool,
}

#[derive(Deserialize)]
pub struct Day {
    /// 0 is Sunday.
    pub weekday: usize,
    pub condition: String,
    pub high: String,
    pub low: String,
}

#[derive(Deserialize)]
pub struct Weather {
    pub condition: String,
    pub temp: String,
    pub humidity: String,
    pub days: Vec<Day>,
}

#[derive(Deserialize)]
pub struct Page {
    pub ring: Option<Ring>,
    pub reminder: String,
    pub music: Option<Music>,
    pub weather: Option<Weather>,
}

#[derive(Deserialize)]
pub struct Row {
    pub id: String,
    pub label: String,
    pub sub: String,
    pub kind: String,
    pub value: String,
    pub on: bool,
    pub button: String,
    /// Bit 0 is Sunday.
    pub days: u8,
    pub swatches: Vec<String>,
    pub row_tap: bool,
    pub locked: bool,
}

#[derive(Deserialize)]
pub struct Action {
    pub id: String,
    pub label: String,
    pub danger: bool,
}

#[derive(Deserialize)]
pub struct Choice {
    pub label: String,
    pub ground: String,
    pub accent: String,
}

#[derive(Deserialize)]
pub struct Settings {
    pub categories: Vec<String>,
    pub cat: i32,
    pub title: String,
    pub blurb: String,
    pub note: String,
    pub actions: Vec<Action>,
    pub rows: Vec<Row>,
    pub picker: String,
    pub options: Vec<Choice>,
    pub chosen: i32,
}

/// What the daemon says. With `show` false the rest is absent.
#[derive(Deserialize)]
#[serde(default)]
pub struct State {
    pub show: bool,
    pub phase: String,
    pub heard: String,
    pub reply: String,
    pub failed: bool,
    pub volume: f32,
    pub brightness: f32,
    pub mic_on: bool,
    pub timers: Vec<Timer>,
    pub settings_open: bool,
    pub boot: bool,
    pub progress: f32,
    /// The screen's language: "it", "en", or whatever else the settings offer.
    pub lang: String,
}

impl Default for State {
    fn default() -> Self {
        Self {
            show: false,
            phase: "idle".into(),
            heard: String::new(),
            reply: String::new(),
            failed: false,
            volume: 0.0,
            brightness: 0.0,
            mic_on: true,
            timers: Vec::new(),
            settings_open: false,
            boot: false,
            progress: 0.0,
            lang: String::new(),
        }
    }
}

#[derive(Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Command {
    Hidden,
    Talk,
    Volume { value: f32 },
    Brightness { value: f32 },
    Mic { on: bool },
    TimerStart { seconds: i32 },
    TimerCancel { id: String },
    Settings,
    Touch,
    Tap { target: String, cat: i32, id: String, part: i32, opt: i32, label: String },
    RingStop,
    RingSnooze,
    ReminderDone,
    MusicToggle,
    MusicNext,
    MusicPrevious,
    MusicEnd,
    WeatherClose,
}

pub struct Link {
    stream: UnixStream,
    unread: Vec<u8>,
}

impl Link {
    pub fn connect() -> io::Result<Self> {
        let stream = UnixStream::connect(SOCKET)?;
        stream.set_nonblocking(true)?;
        Ok(Self { stream, unread: Vec::new() })
    }

    pub fn fd(&self) -> i32 {
        self.stream.as_raw_fd()
    }

    /// What has arrived since the last call. An error means the daemon is gone.
    pub fn receive(&mut self) -> io::Result<Vec<Message>> {
        let mut chunk = [0u8; 4096];
        loop {
            match self.stream.read(&mut chunk) {
                Ok(0) => return Err(ErrorKind::UnexpectedEof.into()),
                Ok(n) => self.unread.extend_from_slice(&chunk[..n]),
                Err(error) if error.kind() == ErrorKind::WouldBlock => break,
                Err(error) => return Err(error),
            }
        }
        let mut messages = Vec::new();
        while let Some(end) = self.unread.iter().position(|&b| b == b'\n') {
            let line: Vec<u8> = self.unread.drain(..=end).collect();
            match serde_json::from_slice(&line) {
                Ok(message) => messages.push(message),
                Err(error) => eprintln!("unreadable message: {error}"),
            }
        }
        Ok(messages)
    }

    pub fn send(&mut self, command: &Command) -> io::Result<()> {
        let mut line = serde_json::to_vec(command)?;
        line.push(b'\n');
        // Commands are a few bytes, far less than the socket holds.
        self.stream.write_all(&line)
    }
}
