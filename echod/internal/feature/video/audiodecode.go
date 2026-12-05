//go:build !dot && !panel

package video

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// DecodeAudio runs the image's ffmpeg over the sound read from in (any container and codec it was
// built with), under the video decoder's user and limits, and gives back 16-bit little-endian PCM at
// rate with channels. It ends with ctx, or when pcm is closed; the caller closes pcm.
func DecodeAudio(ctx context.Context, in io.Reader, rate, channels int) (pcm *os.File, err error) {
	cred, err := decoderCred()
	if err != nil {
		return nil, err
	}
	name, argv := wrap(decoderPath(), []string{
		"-hide_banner", "-loglevel", "error", "-i", "pipe:0", "-vn",
		"-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "pipe:1",
	})
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = "/"
	cmd.Env = decoderEnv
	cmd.Stdin = in
	cmd.Stdout = write
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Start()
	write.Close() // the child's now, or nobody's
	if err != nil {
		read.Close()
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return read, nil
}
