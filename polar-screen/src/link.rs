//! The connection to the daemon: its state comes in and what the finger asks for goes out, as JSON
//! lines (echod/internal/feature/polarui).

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
    /// What it was set for, in seconds.
    pub total: u64,
    pub active: bool,
    /// Set on the device, so the screen may pause and resume it.
    pub local: bool,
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
    /// Seconds; `duration` is 0 when the source does not say.
    pub position: f32,
    pub duration: f32,
    pub seekable: bool,
    /// A file of RGBA pixels, "" for no cover.
    pub art: String,
    pub art_width: u32,
    pub art_height: u32,
    pub art_seq: u64,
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
    /// Asked for by name: the screen turns to the weather page.
    pub open: bool,
    pub condition: String,
    pub temp: String,
    pub humidity: String,
    pub days: Vec<Day>,
}

#[derive(Deserialize)]
pub struct Button {
    pub id: String,
    pub label: String,
    pub style: String,
}

#[derive(Deserialize)]
pub struct Line {
    pub id: String,
    pub title: String,
    pub detail: String,
    pub mark: bool,
}

/// One of the four shapes every other screen takes: a card, a list, an entry or a picture.
#[derive(Deserialize)]
pub struct View {
    pub kind: String,
    pub title: String,
    pub text: String,
    pub note: String,
    pub buttons: Vec<Button>,
    pub rows: Vec<Line>,
    pub value: String,
    pub keys: String,
    pub masked: bool,
    /// A file of RGBA pixels, "" for none.
    pub image: String,
    pub width: u32,
    pub height: u32,
    pub seq: u64,
    pub modal: bool,
}

#[derive(Deserialize)]
pub struct Page {
    pub view: Option<View>,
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

/// What is always on the screen's mind.
#[derive(Deserialize)]
pub struct State {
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
    /// The screen's language: "it" or "en".
    pub lang: String,
    pub screen_on: bool,
    pub time: String,
    pub suffix: String,
    pub date: String,
    /// The alarm that rings next: "" when none will.
    pub alarm_time: String,
    /// Tomorrow or the weekday; "" for today.
    pub alarm_day: String,
    pub alarm_label: String,
    pub alarm_snooze: bool,
}

#[derive(Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Command {
    Apps,
    Act { id: String, text: String },
    MusicOpen,
    MusicClose,
    Seek { value: f32 },
    Talk,
    Volume { value: f32 },
    Brightness { value: f32 },
    Mic { on: bool },
    TimerStart { seconds: i32 },
    TimerPause { id: String },
    TimerResume { id: String },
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
        // POLAR_SOCKET stands a stand-in for the daemon, to look at pages from a shell.
        let socket = std::env::var("POLAR_SOCKET").unwrap_or_else(|_| SOCKET.into());
        let stream = UnixStream::connect(socket)?;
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
