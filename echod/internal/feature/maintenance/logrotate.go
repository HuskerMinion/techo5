package maintenance

import (
	"log/slog"
	"os"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// logLimit is how long the daemon's log may get before it is moved aside: techo5-run's own limit, which it
// looks at only as the daemon starts, and one that runs for months never does. The Dots' techo5-logs
// empties theirs well before this.
const logLimit = 5_000_000

// moveLogAside starts the log at path again once it is over limit: what there is becomes path.1, in place of
// the last one, and fds, the daemon's output and errors, go on in a new file. It is renamed, not copied, so
// it costs no writes. Only the fds that are that very file are moved: under Fire OS or in the Panel's app
// they are something else, and nothing happens. The helpers that run on write through the daemon
// (lib/helperlog), so they move with it.
func moveLogAside(path string, limit int64, fds ...int) (bool, error) {
	var log unix.Stat_t
	if err := unix.Lstat(path, &log); err != nil || log.Mode&unix.S_IFMT != unix.S_IFREG || log.Size <= limit {
		return false, nil
	}
	var ours []int
	for _, fd := range fds {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil && st.Dev == log.Dev && st.Ino == log.Ino {
			ours = append(ours, fd)
		}
	}
	if len(ours) == 0 {
		return false, nil
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return false, err
	}
	// Root's alone, as techo5-run makes it: it names networks, addresses and devices.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		_ = os.Rename(path+".1", path)
		return false, err
	}
	defer f.Close()
	for _, fd := range ours {
		if err := unix.Dup3(int(f.Fd()), fd, 0); err != nil {
			return false, err
		}
	}
	return true, nil
}

// limitLog is moveLogAside for the daemon's own log.
func limitLog() {
	switch moved, err := moveLogAside(layout.LogPath, logLimit, unix.Stdout, unix.Stderr); {
	case err != nil:
		slog.Warn("the log could not be moved aside", "err", err)
	case moved:
		slog.Info("the log was over its limit; the older part is kept beside it", "file", layout.LogPath+".1")
	}
}
