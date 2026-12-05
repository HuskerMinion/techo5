//! The Echo's framebuffer: a portrait panel with several pages, shown by panning to one.

use std::fs::{File, OpenOptions};
use std::io;
use std::os::fd::AsRawFd;

use slint::platform::software_renderer::PremultipliedRgbaColor as Pixel;

const FBIOGET_VSCREENINFO: i32 = 0x4600;
const FBIOGET_FSCREENINFO: i32 = 0x4602;
const FBIOPAN_DISPLAY: i32 = 0x4606;

// Indexes into fb_var_screeninfo seen as 40 words.
const XRES: usize = 0;
const YRES: usize = 1;
const YRES_VIRTUAL: usize = 3;
const YOFFSET: usize = 5;
const BITS_PER_PIXEL: usize = 6;
const RED_OFFSET: usize = 8;

pub struct Framebuffer {
    file: File,
    memory: *mut u8,
    length: usize,
    var: [u32; 40],
    pub width: usize,
    pub height: usize,
    pub pages: usize,
    line_bytes: usize,
    swap_red_blue: bool,
}

fn check(result: i32) -> io::Result<()> {
    if result < 0 {
        Err(io::Error::last_os_error())
    } else {
        Ok(())
    }
}

impl Framebuffer {
    pub fn open(path: &str) -> io::Result<Self> {
        let file = OpenOptions::new().read(true).write(true).open(path)?;
        let fd = file.as_raw_fd();
        let mut var = [0u32; 40];
        // fb_fix_screeninfo is 80 bytes on 64 bit; line_length is at byte 48.
        let mut fix = [0u64; 10];
        // SAFETY: both buffers are as large as the structures the kernel writes.
        unsafe {
            check(libc::ioctl(fd, FBIOGET_VSCREENINFO as _, var.as_mut_ptr()))?;
            check(libc::ioctl(fd, FBIOGET_FSCREENINFO as _, fix.as_mut_ptr()))?;
        }
        if var[BITS_PER_PIXEL] != 32 {
            return Err(io::Error::other("the framebuffer is not 32 bits per pixel"));
        }
        let (width, height) = (var[XRES] as usize, var[YRES] as usize);
        let line_bytes = (fix[6] & 0xffff_ffff) as usize;
        let pages = (var[YRES_VIRTUAL] as usize / height).max(1);
        let length = line_bytes * height * pages;
        // SAFETY: a shared mapping of the framebuffer, unmapped on drop.
        let memory = unsafe {
            libc::mmap(
                std::ptr::null_mut(),
                length,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                fd,
                0,
            )
        };
        if memory == libc::MAP_FAILED {
            return Err(io::Error::last_os_error());
        }
        Ok(Self {
            file,
            memory: memory.cast(),
            length,
            swap_red_blue: var[RED_OFFSET] == 16,
            var,
            width,
            height,
            pages,
            line_bytes,
        })
    }

    /// Copies a rectangle of `source` (the whole screen, `width` pixels a row) onto a page.
    pub fn copy(&mut self, page: usize, source: &[Pixel], x: usize, y: usize, w: usize, h: usize) {
        let x_end = (x + w).min(self.width);
        let y_end = (y + h).min(self.height);
        for row in y..y_end {
            let from = &source[row * self.width + x..row * self.width + x_end];
            let offset = (page * self.height + row) * self.line_bytes + x * 4;
            // SAFETY: page, row and columns are inside the mapping, and rows are 4-byte aligned.
            let to = unsafe {
                std::slice::from_raw_parts_mut(self.memory.add(offset).cast::<u32>(), from.len())
            };
            for (out, pixel) in to.iter_mut().zip(from) {
                let (first, third) = if self.swap_red_blue {
                    (pixel.blue, pixel.red)
                } else {
                    (pixel.red, pixel.blue)
                };
                *out = u32::from_le_bytes([first, pixel.green, third, 255]);
            }
        }
    }

    pub fn show(&mut self, page: usize) -> io::Result<()> {
        self.var[YOFFSET] = (page * self.height) as u32;
        // SAFETY: var is a whole fb_var_screeninfo.
        check(unsafe {
            libc::ioctl(self.file.as_raw_fd(), FBIOPAN_DISPLAY as _, self.var.as_mut_ptr())
        })
    }
}

impl Drop for Framebuffer {
    fn drop(&mut self) {
        // SAFETY: mapped in open with this length.
        unsafe { libc::munmap(self.memory.cast(), self.length) };
    }
}
