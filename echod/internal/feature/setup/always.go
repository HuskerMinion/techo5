package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The page kept up (config.Security.SetupAlways): switched from the device's own settings screen and
// nowhere else. A browser still gets in by a press on the device, once: it is then remembered until
// the page is switched off.

const (
	// remembersFor is how long a remembered browser keeps its cookie: the most Chrome allows.
	remembersFor = 400 * 24 * time.Hour
	// mostRemembered bounds the browsers remembered; the oldest goes first.
	mostRemembered = 8
)

// Always is whether the page is kept up.
func (f *Feature) Always() bool { return config.Get().Security.SetupAlways }

// SetAlways keeps the page up, or stops keeping it: off closes it and forgets every browser. For the
// device's settings screen only.
func (f *Feature) SetAlways(on bool) error {
	if err := config.Set().Security().SetupAlways(on); err != nil {
		return err
	}
	slog.Info("setup page: kept up", "on", on)
	if on {
		f.Open()
		return nil
	}
	f.Close()
	return nil
}

func browserHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func rememberBrowser(token string) {
	if !config.Get().Security.SetupAlways {
		return
	}
	if err := config.Set().Security().RememberBrowser(browserHash(token), mostRemembered); err != nil {
		slog.Error("setup page: a browser could not be remembered", "err", err)
	}
}

func forgetBrowser(token string) {
	if !remembered(token) {
		return
	}
	if err := config.Set().Security().ForgetBrowser(browserHash(token)); err != nil {
		slog.Error("setup page: a browser could not be forgotten", "err", err)
	}
}

func remembered(token string) bool {
	s := config.Get().Security
	return token != "" && s.SetupAlways && slices.Contains(s.SetupBrowsers, browserHash(token))
}

// cookieSeconds is how long a browser keeps the cookie it is let in by.
func cookieSeconds() int {
	if config.Get().Security.SetupAlways {
		return int(remembersFor / time.Second)
	}
	return int(life / time.Second)
}
