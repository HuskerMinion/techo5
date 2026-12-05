//! Polar's screen on the Echo Show 8: the everyday pages, drawn by Slint's software renderer straight
//! on the framebuffer. The daemon lends it the screen (link.rs); without the daemon it draws nothing.
//!
//! SIGUSR1 writes what is on screen to /run/polar-screen.raw, SIGUSR2 steps through the settings:
//! both are for looking at the pages from a shell.

mod clock;
mod fb;
mod link;
mod pages;
mod settings;
mod touch;

use std::cell::RefCell;
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, Instant};

use slint::platform::software_renderer::{
    MinimalSoftwareWindow, PremultipliedRgbaColor, RenderingRotation, RepaintBufferType,
};
use slint::platform::{Platform, WindowAdapter, WindowEvent};
use slint::{ComponentHandle, Global, Model, ModelRc, VecModel};

use link::{Command, Link, Message, State};

slint::include_modules!();

const WIDTH: f32 = 1280.0;
const HEIGHT: f32 = 800.0;
/// The panel refreshes about 56 times a second.
const FRAME: Duration = Duration::from_micros(17_850);
const RETRY: Duration = Duration::from_secs(2);
/// How long the volume stays up after it changes.
const VOLUME_HINT: Duration = Duration::from_secs(2);
/// Untouched for this long, the settings shut and the clock comes back.
const IDLE_HOME: Duration = Duration::from_secs(30);
const SHOT: &str = "/run/polar-screen.raw";

static STOP: AtomicBool = AtomicBool::new(false);
static SHOOT: AtomicBool = AtomicBool::new(false);
static SHEET: AtomicBool = AtomicBool::new(false);

extern "C" fn signalled(number: libc::c_int) {
    match number {
        libc::SIGUSR1 => SHOOT.store(true, Ordering::Relaxed),
        libc::SIGUSR2 => SHEET.store(true, Ordering::Relaxed),
        _ => STOP.store(true, Ordering::Relaxed),
    }
}

struct EchoPlatform {
    window: Rc<MinimalSoftwareWindow>,
    start: Instant,
}

impl Platform for EchoPlatform {
    fn create_window_adapter(&self) -> Result<Rc<dyn WindowAdapter>, slint::PlatformError> {
        Ok(self.window.clone())
    }

    fn duration_since_start(&self) -> Duration {
        self.start.elapsed()
    }
}

/// x, y, width, height in panel pixels.
type Area = (usize, usize, usize, usize);

/// The panel and what is drawn for it. Slint draws into ordinary memory; only what changed goes to
/// the framebuffer, which is slow to read back and so is never blended into.
struct Screen {
    panel: fb::Framebuffer,
    canvas: Vec<PremultipliedRgbaColor>,
    /// What each page has not been given since it was last shown.
    missing: Vec<Vec<Area>>,
    page: usize,
}

impl Screen {
    fn open() -> std::io::Result<Self> {
        let panel = fb::Framebuffer::open("/dev/fb0")?;
        let canvas = vec![PremultipliedRgbaColor::default(); panel.width * panel.height];
        let missing = vec![Vec::new(); panel.pages];
        Ok(Self { panel, canvas, missing, page: 0 })
    }

    /// Whatever the pages hold is not ours any more: each gets the whole picture next time.
    fn forget(&mut self) {
        let whole = (0, 0, self.panel.width, self.panel.height);
        for list in &mut self.missing {
            *list = vec![whole];
        }
    }

    fn draw(&mut self, window: &MinimalSoftwareWindow) -> std::io::Result<()> {
        let mut changed: Vec<Area> = Vec::new();
        let width = self.panel.width;
        let canvas = &mut self.canvas;
        window.draw_if_needed(|renderer| {
            renderer.set_rendering_rotation(RenderingRotation::Rotate90);
            let region = renderer.render(canvas, width);
            changed.extend(region.iter().map(|(origin, size)| {
                (
                    origin.x.max(0) as usize,
                    origin.y.max(0) as usize,
                    size.width as usize,
                    size.height as usize,
                )
            }));
        });
        if changed.is_empty() {
            return Ok(());
        }
        for list in &mut self.missing {
            list.extend_from_slice(&changed);
        }
        self.page = (self.page + 1) % self.panel.pages;
        for (x, y, w, h) in self.missing[self.page].drain(..) {
            self.panel.copy(self.page, &self.canvas, x, y, w, h);
        }
        self.panel.show(self.page)
    }

    fn shoot(&self) -> std::io::Result<()> {
        // SAFETY: a pixel is four bytes with no padding.
        let bytes = unsafe {
            std::slice::from_raw_parts(self.canvas.as_ptr().cast::<u8>(), self.canvas.len() * 4)
        };
        std::fs::write(SHOT, bytes)
    }
}

type Outbox = Rc<RefCell<Vec<Command>>>;

/// Queues what the pages ask for; the loop sends it.
fn listen(ui: &Main, outbox: &Outbox) {
    let queue = || {
        let outbox = outbox.clone();
        move |command: Command| outbox.borrow_mut().push(command)
    };
    let send = queue();
    ui.on_talk(move || send(Command::Talk));
    let send = queue();
    ui.on_set_volume(move |value| send(Command::Volume { value }));
    let send = queue();
    ui.on_set_brightness(move |value| send(Command::Brightness { value }));
    let send = queue();
    ui.on_set_mic(move |on| send(Command::Mic { on }));
    let send = queue();
    ui.on_start_timer(move |seconds| send(Command::TimerStart { seconds }));
    let send = queue();
    ui.on_cancel_timer(move |id| send(Command::TimerCancel { id: id.into() }));
    let send = queue();
    ui.on_all_settings(move || send(Command::Settings));
    let send = queue();
    ui.on_act(move |what| {
        if let Some(command) = pages::command(&what) {
            send(command);
        }
    });
    let send = queue();
    ui.on_tap(move |target, cat, id, part, opt, label| {
        send(Command::Tap {
            target: target.into(),
            cat,
            id: id.into(),
            part,
            opt,
            label: label.into(),
        })
    });
}

fn countdown(seconds: u64) -> String {
    let (hours, minutes, seconds) = (seconds / 3600, seconds / 60 % 60, seconds % 60);
    if hours > 0 {
        format!("{hours}:{minutes:02}:{seconds:02}")
    } else {
        format!("{minutes}:{seconds:02}")
    }
}

/// Whether the screen's words are Italian; English otherwise.
fn italian(ui: &Main) -> bool {
    Words::get(ui).get_italian()
}

fn apply(ui: &Main, state: &State) {
    Words::get(ui).set_italian(state.lang == "it");
    ui.set_phase(state.phase.as_str().into());
    ui.set_heard(state.heard.as_str().into());
    ui.set_reply(state.reply.as_str().into());
    ui.set_failed(state.failed);
    ui.set_volume(state.volume);
    ui.set_brightness(state.brightness);
    ui.set_mic_on(state.mic_on);
    ui.set_settings_open(state.settings_open);
    ui.set_boot(state.boot);
    ui.set_progress(state.progress);
    let rows: Vec<TimerRow> = state
        .timers
        .iter()
        .map(|t| TimerRow {
            id: t.id.as_str().into(),
            label: match (t.active, italian(ui)) {
                (true, _) => t.name.as_str().into(),
                (false, true) => "in pausa".into(),
                (false, false) => "paused".into(),
            },
            left: countdown(t.left).into(),
        })
        .collect();
    ui.set_timers(ModelRc::new(VecModel::from(rows)));
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    // SAFETY: the handler only stores to atomics.
    unsafe {
        let handler = signalled as extern "C" fn(libc::c_int) as usize;
        for number in [libc::SIGINT, libc::SIGTERM, libc::SIGHUP, libc::SIGUSR1, libc::SIGUSR2] {
            libc::signal(number, handler);
        }
    }

    let mut screen = Screen::open()?;
    let mut touch = touch::Touch::open("fts_ts")?;

    let window = MinimalSoftwareWindow::new(RepaintBufferType::ReusedBuffer);
    slint::platform::set_platform(Box::new(EchoPlatform {
        window: window.clone(),
        start: Instant::now(),
    }))
    .map_err(|e| e.to_string())?;
    let ui = Main::new().map_err(|e| e.to_string())?;
    window.set_size(slint::PhysicalSize::new(WIDTH as u32, HEIGHT as u32));
    ui.show().map_err(|e| e.to_string())?;
    let outbox: Outbox = Rc::default();
    listen(&ui, &outbox);

    let mut link: Option<Link> = None;
    let mut tried: Option<Instant> = None;
    let mut shown = false;
    let mut volume: Option<f32> = None;
    let mut volume_changed: Option<Instant> = None;
    let mut touched = Instant::now();

    while !STOP.load(Ordering::Relaxed) {
        let frame_start = Instant::now();

        if link.is_none() && tried.is_none_or(|at| at.elapsed() >= RETRY) {
            tried = Some(Instant::now());
            link = Link::connect().ok();
        }

        // What the daemon last asked: Some(true) to show, Some(false) to stop drawing.
        let mut asked = None;
        if let Some(connection) = &mut link {
            match connection.receive() {
                Ok(messages) => {
                    for message in messages {
                        let state = match message {
                            Message::State(state) => state,
                            Message::Page(page) => {
                                pages::apply(&ui, &page, italian(&ui));
                                continue;
                            }
                            Message::Settings(settings) => {
                                settings::apply(&ui, &settings);
                                continue;
                            }
                        };
                        asked = Some(state.show);
                        if !state.show {
                            continue;
                        }
                        apply(&ui, &state);
                        if volume.is_some_and(|old| old != state.volume) {
                            volume_changed = Some(Instant::now());
                        }
                        volume = Some(state.volume);
                    }
                }
                Err(error) => {
                    eprintln!("the daemon is gone: {error}");
                    link = None;
                    asked = Some(false);
                }
            }
        }

        match asked {
            Some(false) => {
                if shown {
                    // Lift the finger, so nothing is left pressed when the screen comes back.
                    window
                        .dispatch_event_with_result(WindowEvent::PointerExited)
                        .map_err(|e| e.to_string())?;
                    ui.set_sheet_open(false);
                    touch.grab(false)?;
                    shown = false;
                }
                // The daemon waits for this before it draws.
                if let Some(connection) = &mut link {
                    if connection.send(&Command::Hidden).is_err() {
                        link = None;
                    }
                }
            }
            Some(true) if !shown => {
                touch.discard();
                touch.grab(true)?;
                screen.forget();
                window.request_redraw();
                touched = Instant::now();
                shown = true;
            }
            _ => {}
        }

        // Before the events, so Slint times them by now: it reckons a drag's speed from that.
        slint::platform::update_timers_and_animations();
        if shown {
            for event in touch.events(WIDTH, HEIGHT) {
                if matches!(event, WindowEvent::PointerPressed { .. }) {
                    // So the daemon does not take a unit in use for an idle one.
                    outbox.borrow_mut().push(Command::Touch);
                }
                touched = Instant::now();
                window.dispatch_event_with_result(event).map_err(|e| e.to_string())?;
            }
        }

        if touched.elapsed() >= IDLE_HOME {
            ui.set_sheet_open(false);
            // A running timer keeps its page up.
            if ui.get_timers().row_count() == 0 {
                ui.set_page(0);
            }
        }
        // From a shell: nothing, the pulled-down settings, the full ones, and shut again.
        if SHEET.swap(false, Ordering::Relaxed) {
            if ui.get_settings_open() {
                ui.invoke_tap("done".into(), 0, "".into(), 0, 0, "".into());
            } else if ui.get_sheet_open() {
                ui.set_sheet_open(false);
                ui.invoke_all_settings();
            } else {
                ui.set_sheet_open(true);
            }
            touched = Instant::now();
        }
        ui.set_volume_hint(volume_changed.is_some_and(|at| at.elapsed() < VOLUME_HINT));
        let now = clock::now(italian(&ui));
        ui.set_time(now.time.into());
        ui.set_date(now.date.into());

        slint::platform::update_timers_and_animations();
        if shown {
            screen.draw(&window)?;
        }
        if SHOOT.swap(false, Ordering::Relaxed) {
            screen.shoot()?;
        }

        for command in outbox.borrow_mut().drain(..) {
            if let Some(connection) = &mut link {
                if let Err(error) = connection.send(&command) {
                    eprintln!("sending to the daemon: {error}");
                    link = None;
                }
            }
        }

        // Keep to the panel's rate while things move; otherwise wait for a finger, the daemon or the
        // next second.
        if shown && window.has_active_animations() {
            std::thread::sleep(FRAME.saturating_sub(frame_start.elapsed()));
        } else {
            let touch_fd = if shown { touch.fd() } else { -1 };
            let link_fd = link.as_ref().map_or(-1, Link::fd);
            let mut waiting = [touch_fd, link_fd]
                .map(|fd| libc::pollfd { fd, events: libc::POLLIN, revents: 0 });
            // SAFETY: the count is the array's length.
            unsafe { libc::poll(waiting.as_mut_ptr(), waiting.len() as _, 200) };
        }
    }
    Ok(())
}
