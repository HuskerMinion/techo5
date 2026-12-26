package libraries

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// awayConnector fails every connect with the error set in away, and counts the connects.
type awayConnector struct {
	inner Connector
	away  atomic.Pointer[error]
	dials atomic.Int32
}

func (c *awayConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	c.dials.Add(1)
	if err := c.away.Load(); err != nil {
		return nil, *err
	}
	return c.inner.Connect(ctx, lib)
}

// awayManager returns a manager whose library just failed a listing with err, and the states its
// add-on is told from there on.
func awayManager(t *testing.T, err error) (*Manager, *awayConnector, string, func() []string) {
	t.Helper()
	c := &awayConnector{inner: &DirConnector{Root: t.TempDir()}}
	var told []string
	m := newTestManager(t, c, func(o *Options) {
		o.OnStateChange = func(_ string, st addonapi.LibraryStatus) { told = append(told, st.State) }
	})
	v, aerr := m.Add(t.Context(), Library{Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "old"})
	if aerr != nil {
		t.Fatalf("Add: %v", aerr)
	}
	if aerr := m.Assign("emu", "roms", v.ID, ""); aerr != nil {
		t.Fatalf("Assign: %v", aerr)
	}
	time.Sleep(DefaultIdleTimeout + time.Second) // the connection Add made is closed
	c.away.Store(&err)
	c.dials.Store(0)
	told = nil
	if _, _, lerr := m.List(t.Context(), "emu", "roms", "", "", 10); !errors.Is(lerr, serve.ErrLibraryUnreachable) {
		t.Fatalf("List while away = %v, want ErrLibraryUnreachable", lerr)
	}
	return m, c, v.ID, func() []string { synctest.Wait(); return told }
}

// An add-on that is told "unreachable" stops asking and waits for the event that the library is back,
// so the device has to look again by itself.
func TestUnreachableLibraryComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _, told := awayManager(t, context.DeadlineExceeded)

		time.Sleep(10 * time.Minute)
		if got := told(); !slices.Equal(got, []string{addonapi.LibraryUnreachable}) {
			t.Fatalf("told while away: %v, want one unreachable", got)
		}

		c.away.Store(nil)
		time.Sleep(2 * time.Minute)
		if got := told(); !slices.Equal(got, []string{addonapi.LibraryUnreachable, addonapi.LibraryOK}) {
			t.Fatalf("told after it came back: %v, want unreachable, ok", got)
		}
		if st := m.Status("emu", []addonapi.LibraryUse{{ID: "roms"}}); st[0].State != addonapi.LibraryOK {
			t.Fatalf("Status = %+v, want ok", st)
		}

		c.dials.Store(0)
		time.Sleep(time.Hour)
		if n := c.dials.Load(); n != 0 {
			t.Errorf("%d connects in the hour after it came back, want none", n)
		}
	})
}

// Each time it goes away and comes back the add-on is told once, and however often something fails in
// between, the share is asked once a minute, not once a minute for each failure.
func TestLibraryAwaySeveralTimes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _, told := awayManager(t, context.DeadlineExceeded)
		away := c.away.Load()
		want := []string{addonapi.LibraryUnreachable}
		for _, d := range []time.Duration{10 * time.Second, 5 * time.Minute, 24 * time.Hour} {
			c.dials.Store(0)
			for range 3 {
				_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
			}
			time.Sleep(d)
			if n, most := c.dials.Load(), 3+int32(d/time.Minute); n > most {
				t.Errorf("%d connects in %v away, want at most %d", n, d, most)
			}
			c.away.Store(nil)
			time.Sleep(2 * time.Minute)
			want = append(want, addonapi.LibraryOK)
			if got := told(); !slices.Equal(got, want) {
				t.Fatalf("told after %v away: %v, want %v", d, got, want)
			}
			time.Sleep(DefaultIdleTimeout + time.Second)
			c.away.Store(away)
			_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
			want = append(want, addonapi.LibraryUnreachable)
		}
	})
}

// Short dropouts that come again and again (poor Wi-Fi) are each over within two minutes.
func TestLibraryAwayBrieflyAgainAndAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _, told := awayManager(t, context.DeadlineExceeded)
		away := c.away.Load()
		for i := range 9 {
			time.Sleep(10 * time.Second)
			c.away.Store(nil)
			time.Sleep(110 * time.Second)
			if got := told(); got[len(got)-1] != addonapi.LibraryOK {
				t.Fatalf("dropout %d: still unreachable after two minutes", i+1)
			}
			time.Sleep(2 * time.Minute)
			c.away.Store(away)
			_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
		}
	})
}

// A share that answers again but refuses the sign-in (its password changed meanwhile) is not back.
func TestLibraryBackWithAnotherPassword(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, c, _, told := awayManager(t, context.DeadlineExceeded)
		refused := error(errAuthFailed)
		c.away.Store(&refused)
		c.dials.Store(0)
		time.Sleep(time.Hour)
		if n := c.dials.Load(); n != 1 {
			t.Errorf("%d connects, want one refused sign-in", n)
		}
		if got := told(); !slices.Equal(got, []string{addonapi.LibraryUnreachable}) {
			t.Errorf("told %v, want no ok", got)
		}
	})
}

// A sign-in the share refused is not repeated: a NAS locks the account, or the device, after a few.
func TestRefusedSignInIsNotRepeated(t *testing.T) {
	for _, refused := range []error{errAuthFailed, os.ErrPermission} {
		synctest.Test(t, func(t *testing.T) {
			m, c, id, told := awayManager(t, refused)
			time.Sleep(time.Hour)
			if n := c.dials.Load(); n != 1 {
				t.Errorf("%v: %d connects, want only the add-on's own", refused, n)
			}

			// The owner types the new password: the add-on hears that the library is back.
			c.away.Store(nil)
			if _, err := m.Edit(t.Context(), Library{ID: id, Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "new"}); err != nil {
				t.Fatalf("Edit: %v", err)
			}
			if got := told(); !slices.Equal(got, []string{addonapi.LibraryUnreachable, addonapi.LibraryOK}) {
				t.Errorf("%v: told %v after the edit, want unreachable, ok", refused, got)
			}
		})
	}
}

// halfShare answers a look at its folder and fails every listing.
type halfShare struct{ Share }

func (halfShare) ReadDir(context.Context, string) ([]Entry, error) { return nil, io.ErrUnexpectedEOF }

// An add-on that starts over at every "ok" and fails again must not do so every minute for good.
func TestLookAgainSlowsDownWhenItKeepsFailing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := &DirConnector{Root: t.TempDir()}
		var half atomic.Bool
		var m *Manager
		var oks atomic.Int32
		m = newTestManager(t, fakeConnector{connect: func(ctx context.Context, lib Library) (Share, error) {
			sh, err := inner.Connect(ctx, lib)
			if half.Load() && err == nil {
				sh = halfShare{sh}
			}
			return sh, err
		}}, func(o *Options) {
			o.OnStateChange = func(_ string, st addonapi.LibraryStatus) {
				if half.Load() && st.State == addonapi.LibraryOK {
					oks.Add(1)
					go func() { _, _, _ = m.List(context.Background(), "emu", "roms", "", "", 10) }()
				}
			}
		})
		v, err := m.Add(t.Context(), Library{Name: "NAS", Host: "198.51.100.10", Share: "games"})
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
			t.Fatalf("Assign: %v", err)
		}
		time.Sleep(DefaultIdleTimeout + time.Second)
		half.Store(true)
		_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
		time.Sleep(24 * time.Hour)
		if n := oks.Load(); n < 140 || n > 150 {
			t.Errorf("%d times ok in a day, want about one every ten minutes", n)
		}

		// Saving the library on the setup page starts over: the next failure is looked at in a minute.
		half.Store(false)
		if _, err := m.Edit(t.Context(), Library{ID: v.ID, Name: "NAS", Host: "198.51.100.10", Share: "games"}); err != nil {
			t.Fatalf("Edit: %v", err)
		}
		m.pool.unreachable(v.ID, context.DeadlineExceeded)
		time.Sleep(2 * time.Minute)
		if st := m.Status("emu", []addonapi.LibraryUse{{ID: "roms"}}); st[0].State != addonapi.LibraryOK {
			t.Errorf("Status 2 minutes after the edit = %+v, want ok", st)
		}
	})
}

// New settings that could not be written do not stay, and neither does "ok": the share is still looked at.
func TestLibraryComesBackAfterAFailedSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, id, told := awayManager(t, context.DeadlineExceeded)
		c.away.Store(nil)
		if err := os.Mkdir(m.configPath+".new", 0o700); err != nil { // the file can't be written
			t.Fatal(err)
		}
		if _, err := m.Edit(t.Context(), Library{ID: id, Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "new"}); err == nil {
			t.Fatal("Edit saved, want an error")
		}
		time.Sleep(2 * time.Minute)
		if got := told(); !slices.Equal(got, []string{addonapi.LibraryUnreachable, addonapi.LibraryOK}) {
			t.Errorf("told %v, want unreachable, ok", got)
		}
	})
}

// A connect that began with the old settings and fails after new ones are saved says nothing about them.
func TestOldConnectFailsAfterAnEdit(t *testing.T) {
	for _, old := range []error{context.DeadlineExceeded, errAuthFailed} {
		t.Run(old.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var slow atomic.Bool
				inner := &DirConnector{Root: t.TempDir()}
				var told []string
				m := newTestManager(t, fakeConnector{connect: func(ctx context.Context, lib Library) (Share, error) {
					if slow.Load() && lib.Password == "old" {
						time.Sleep(5 * time.Second)
						return nil, old
					}
					return inner.Connect(ctx, lib)
				}}, func(o *Options) {
					o.OnStateChange = func(_ string, st addonapi.LibraryStatus) { told = append(told, st.State) }
				})
				lib := Library{Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "old"}
				v, err := m.Add(t.Context(), lib)
				if err != nil {
					t.Fatalf("Add: %v", err)
				}
				if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
					t.Fatalf("Assign: %v", err)
				}
				time.Sleep(DefaultIdleTimeout + time.Second)
				slow.Store(true)
				told = nil
				go func() { _, _, _ = m.List(context.Background(), "emu", "roms", "", "", 10) }()
				time.Sleep(time.Second)
				lib.ID, lib.Password = v.ID, "new"
				if _, err := m.Edit(t.Context(), lib); err != nil {
					t.Fatalf("Edit: %v", err)
				}
				time.Sleep(time.Hour)
				synctest.Wait()
				if slices.Contains(told, addonapi.LibraryUnreachable) {
					t.Errorf("told %v after the edit, want no unreachable", told)
				}
			})
		})
	}
}

func TestRemovedLibraryIsNotLookedAtAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, id, _ := awayManager(t, context.DeadlineExceeded)
		if err := m.Remove(id); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		c.dials.Store(0)
		time.Sleep(time.Hour)
		if n := c.dials.Load(); n != 0 {
			t.Errorf("%d connects to a removed library, want none", n)
		}
	})
}
