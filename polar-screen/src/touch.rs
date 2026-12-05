//! One finger from the touch controller, as Slint pointer events.

use std::fs::{File, OpenOptions};
use std::io::{self, Read};
use std::os::fd::AsRawFd;
use std::os::unix::fs::OpenOptionsExt;
use std::time::{Duration, Instant};

use slint::platform::{PointerEventButton, WindowEvent};
use slint::LogicalPosition;

const EVIOCGRAB: u32 = 0x4004_4590;
const EVIOCGABS: u32 = 0x8018_4540;

const EV_SYN: u16 = 0;
const EV_ABS: u16 = 3;
const ABS_MT_SLOT: u16 = 0x2f;
const ABS_MT_POSITION_X: u16 = 0x35;
const ABS_MT_POSITION_Y: u16 = 0x36;
const ABS_MT_TRACKING_ID: u16 = 0x39;

/// A finger that has moved this far from where it landed is dragging, not tapping.
const DRAG: f32 = 12.0;
/// How long after a drag the lift is told. Slint keeps a list going by itself after a quick drag,
/// far too fast on this panel and with nothing to set it by; it does not for a finger that has been
/// still for 100 ms, so a drag ends where the finger left it.
const SETTLE: Duration = Duration::from_millis(120);

pub struct Touch {
    file: File,
    raw_width: i32,
    raw_height: i32,
    slot: i32,
    x: i32,
    y: i32,
    down: bool,
    was_down: bool,
    landed: LogicalPosition,
    dragged: bool,
    /// The lift of a drag, waiting out SETTLE.
    lift: Option<(Instant, LogicalPosition)>,
}

impl Touch {
    /// Opens the controller. It is shared with the daemon until `grab`.
    pub fn open(name: &str) -> io::Result<Self> {
        for number in 0..16 {
            let sys = format!("/sys/class/input/event{number}/device/name");
            if std::fs::read_to_string(sys).is_ok_and(|found| found.trim() == name) {
                let file = OpenOptions::new()
                    .read(true)
                    .custom_flags(libc::O_NONBLOCK)
                    .open(format!("/dev/input/event{number}"))?;
                let raw_width = axis_maximum(&file, ABS_MT_POSITION_X)? + 1;
                let raw_height = axis_maximum(&file, ABS_MT_POSITION_Y)? + 1;
                return Ok(Self {
                    file,
                    raw_width,
                    raw_height,
                    slot: 0,
                    x: 0,
                    y: 0,
                    down: false,
                    was_down: false,
                    landed: LogicalPosition::new(0.0, 0.0),
                    dragged: false,
                    lift: None,
                });
            }
        }
        Err(io::Error::other(format!("no input device named {name}")))
    }

    /// Takes the controller for this program alone, so the daemon sees none of it, or gives it back.
    pub fn grab(&mut self, alone: bool) -> io::Result<()> {
        // SAFETY: EVIOCGRAB takes an integer.
        if unsafe { libc::ioctl(self.file.as_raw_fd(), EVIOCGRAB as _, libc::c_int::from(alone)) } < 0
        {
            return Err(io::Error::last_os_error());
        }
        Ok(())
    }

    /// Drops what was read while the screen was the daemon's, and any finger held then.
    pub fn discard(&mut self) {
        let _ = self.events(1.0, 1.0);
        self.slot = 0;
        self.down = false;
        self.was_down = false;
        self.lift = None;
    }

    pub fn fd(&self) -> i32 {
        self.file.as_raw_fd()
    }

    /// Everything read since the last call, for a screen `width` by `height` in landscape.
    pub fn events(&mut self, width: f32, height: f32) -> Vec<WindowEvent> {
        let mut events = Vec::new();
        // input_event on 64 bit: two 8-byte times, type, code, value.
        let mut record = [0u8; 24];
        while matches!(self.file.read(&mut record), Ok(24)) {
            let kind = u16::from_le_bytes([record[16], record[17]]);
            let code = u16::from_le_bytes([record[18], record[19]]);
            let value = i32::from_le_bytes([record[20], record[21], record[22], record[23]]);
            match (kind, code) {
                (EV_ABS, ABS_MT_SLOT) => self.slot = value,
                (EV_ABS, ABS_MT_TRACKING_ID) if self.slot == 0 => self.down = value >= 0,
                (EV_ABS, ABS_MT_POSITION_X) if self.slot == 0 => self.x = value,
                (EV_ABS, ABS_MT_POSITION_Y) if self.slot == 0 => self.y = value,
                (EV_SYN, 0) => self.report(width, height, &mut events),
                _ => {}
            }
        }
        if self.lift.is_some_and(|(at, _)| at.elapsed() >= SETTLE) {
            self.finish_lift(&mut events);
        }
        events
    }

    fn finish_lift(&mut self, events: &mut Vec<WindowEvent>) {
        if let Some((_, position)) = self.lift.take() {
            lifted(position, events);
        }
    }

    fn report(&mut self, width: f32, height: f32, events: &mut Vec<WindowEvent>) {
        // The controller reports the panel's portrait frame; the screen is turned a quarter.
        let position = LogicalPosition::new(
            self.y as f32 * width / self.raw_height as f32,
            (self.raw_width - 1 - self.x) as f32 * height / self.raw_width as f32,
        );
        match (self.was_down, self.down) {
            (false, true) => {
                // A new finger before the last drag's lift was told: tell it first.
                self.finish_lift(events);
                self.landed = position;
                self.dragged = false;
                let button = PointerEventButton::Left;
                events.push(WindowEvent::PointerPressed { position, button });
            }
            (true, true) => {
                let (dx, dy) = (position.x - self.landed.x, position.y - self.landed.y);
                self.dragged |= dx.abs() > DRAG || dy.abs() > DRAG;
                events.push(WindowEvent::PointerMoved { position });
            }
            (true, false) if self.dragged => self.lift = Some((Instant::now(), position)),
            (true, false) => lifted(position, events),
            (false, false) => {}
        }
        self.was_down = self.down;
    }
}

fn lifted(position: LogicalPosition, events: &mut Vec<WindowEvent>) {
    let button = PointerEventButton::Left;
    events.push(WindowEvent::PointerReleased { position, button });
    events.push(WindowEvent::PointerExited);
}

fn axis_maximum(file: &File, axis: u16) -> io::Result<i32> {
    // input_absinfo: value, minimum, maximum, fuzz, flat, resolution.
    let mut info = [0i32; 6];
    let request = EVIOCGABS + u32::from(axis);
    // SAFETY: info is the size the request names.
    if unsafe { libc::ioctl(file.as_raw_fd(), request as _, info.as_mut_ptr()) } < 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(info[2])
}
