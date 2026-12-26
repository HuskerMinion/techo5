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

// A share an add-on already found again is not looked at once more, and failing again soon after that
// makes the wait longer.
func TestNoLookOnceAnAddonFoundItAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var looks []time.Duration
		p := newConnPool(nil, time.Minute, nil)
		p.look = func(string) { looks = append(looks, time.Since(start)) }
		p.unreachable("nas", context.DeadlineExceeded)
		time.Sleep(30 * time.Second)
		p.reachable("nas")
		time.Sleep(10 * time.Second)
		p.unreachable("nas", context.DeadlineExceeded)
		time.Sleep(time.Hour)
		synctest.Wait()
		if want := []time.Duration{40*time.Second + 2*lookAgainAfter}; !slices.Equal(looks, want) {
			t.Errorf("looked at after %v, want %v", looks, want)
		}
	})
}

// A refused sign-in stays refused when saving other settings fails: it is not tried again.
func TestRefusedSignInIsNotRepeatedAfterAFailedSave(t *testing.T) {
	for _, refused := range []error{errAuthFailed, os.ErrPermission} {
		synctest.Test(t, func(t *testing.T) {
			m, c, id, _ := awayManager(t, refused)
			if err := os.Mkdir(m.configPath+".new", 0o700); err != nil { // the file can't be written
				t.Fatal(err)
			}
			for range 2 {
				c.away.Store(nil) // the new password is right
				if _, err := m.Edit(t.Context(), Library{ID: id, Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "new"}); err == nil {
					t.Fatal("Edit saved, want an error")
				}
				c.away.Store(&refused) // the old one still is not
				c.dials.Store(0)
				time.Sleep(time.Hour)
				if n := c.dials.Load(); n != 0 {
					t.Errorf("%v: %d connects after the failed save, want none", refused, n)
				}
			}
		})
	}
}

// A sign-in refused while a look is waiting calls that look off.
func TestRefusedSignInStopsTheWaitingLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _, _ := awayManager(t, context.DeadlineExceeded)
		refused := error(errAuthFailed)
		c.away.Store(&refused)
		time.Sleep(10 * time.Second)
		c.dials.Store(0)
		_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
		time.Sleep(time.Hour)
		if n := c.dials.Load(); n != 1 {
			t.Errorf("%d connects, want only the add-on's own", n)
		}
	})
}

// A network failure after a refused sign-in (or an add-on reading on from a file that broke) does not
// make the device sign in again.
func TestRefusedSignInIsNotRepeatedAfterANetworkFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, id, told := awayManager(t, errAuthFailed)
		c.dials.Store(0)
		for range 360 {
			time.Sleep(10 * time.Second)
			m.pool.unreachable(id, io.ErrUnexpectedEOF)
		}
		if n := c.dials.Load(); n != 0 {
			t.Errorf("%d connects in an hour, want none", n)
		}

		// Once an add-on got through, the refusal is over and the next failure is looked at again.
		c.away.Store(nil)
		_, _, _ = m.List(t.Context(), "emu", "roms", "", "", 10)
		m.pool.unreachable(id, io.ErrUnexpectedEOF)
		time.Sleep(5 * time.Minute)
		if got := told(); got[len(got)-1] != addonapi.LibraryOK {
			t.Errorf("told %v, want ok last", got)
		}
	})
}

// Only a refused sign-in can lock an account. A share that denied access is looked at again once the
// network fails too: the NAS may have been starting up.
func TestDeniedAccessIsLookedAtAfterANetworkFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, id, told := awayManager(t, os.ErrPermission)
		m.pool.unreachable(id, context.DeadlineExceeded)
		c.away.Store(nil)
		time.Sleep(5 * time.Minute)
		if got := told(); got[len(got)-1] != addonapi.LibraryOK {
			t.Errorf("told %v, want ok last", got)
		}
	})
}

// Of a failure and a success at the same time, the state told last is the one the looks go by: a library
// told "unreachable" with no look waiting would stay so.
func TestStateToldLastIsTheRightOne(t *testing.T) {
	var p *connPool
	state, during := "", func() { p.reachable("nas") }
	p = newConnPool(nil, time.Minute, func(_, s string) {
		if f := during; f != nil {
			during = nil
			f() // overtakes the report under way
		}
		state = s
	})
	p.look = func(string) {}
	p.unreachable("nas", context.DeadlineExceeded)
	if p.looks["nas"].timer != nil || state != addonapi.LibraryOK {
		t.Errorf("state %q, want ok", state)
	}
}

// A share that fails while new settings are being saved, which then fails too, is still looked at.
func TestLibraryFailsDuringAFailedSave(t *testing.T) {
	c := &awayConnector{inner: &DirConnector{Root: t.TempDir()}}
	m := newTestManager(t, c)
	lib := Library{Name: "NAS", Host: "198.51.100.10", Share: "games", User: "u", Password: "old"}
	v, err := m.Add(t.Context(), lib)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(m.configPath+".new", 0o700); err != nil { // the file can't be written
		t.Fatal(err)
	}
	m.fileMu.Lock() // the save waits
	saved := make(chan error)
	go func() {
		lib.ID, lib.Password = v.ID, "new"
		_, err := m.Edit(context.Background(), lib)
		saved <- err
	}()
	for {
		if cur, _ := m.pool.current(v.ID); cur.Password == "new" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	m.pool.unreachable(v.ID, context.DeadlineExceeded)
	m.fileMu.Unlock()
	if err := <-saved; err == nil {
		t.Fatal("Edit saved, want an error")
	}
	now, _ := m.ViewByID(v.ID)
	m.pool.mu.Lock()
	defer m.pool.mu.Unlock()
	if l := m.pool.looks[v.ID]; now.State != addonapi.LibraryUnreachable || l == nil || l.timer == nil {
		t.Errorf("state %q, look %+v, want unreachable and a look waiting", now.State, l)
	}
}

// The wait can be over at the very moment the look is called off: then the share is not asked either.
func TestLookCalledOffAsItsWaitEnds(t *testing.T) {
	for name, callOff := range map[string]func(p *connPool){
		"changed or removed": func(p *connPool) { p.drop("nas") },
		"failed under new settings": func(p *connPool) {
			p.drop("nas")
			p.unreachable("nas", context.DeadlineExceeded)
		},
		"found again and gone again": func(p *connPool) {
			p.reachable("nas")
			p.unreachable("nas", context.DeadlineExceeded)
		},
		"refused":     func(p *connPool) { p.unreachable("nas", errAuthFailed) },
		"shut down":   func(p *connPool) { _ = p.closeAll() },
		"found again": func(p *connPool) { p.reachable("nas") },
	} {
		p := newConnPool(nil, time.Minute, nil)
		p.look = func(string) { t.Errorf("%s: the share is still asked", name) }
		p.unreachable("nas", context.DeadlineExceeded)
		l := p.looks["nas"]
		turn := l.turn
		callOff(p)
		p.lookDue("nas", l, turn) // what the timer had already started
		_ = p.closeAll()
	}
}
