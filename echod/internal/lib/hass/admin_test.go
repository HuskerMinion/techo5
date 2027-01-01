package hass

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeAdminHA is a Home Assistant that tells administrators from other users the way it does (#796):
// REST's /api/template and a config entry's deletion are refused with a 401 to a token whose user is
// not one of them, which its ban middleware counts as a failed login, while the websocket's
// render_template and auth/current_user answer anyone. admins are the tokens of administrators;
// render is what every template renders to. It counts what it was asked, by method and path or by
// websocket command, and the strikes a real one would count.
type fakeAdminHA struct {
	*httptest.Server
	mu      sync.Mutex
	asked   map[string]int
	strikes int
	deleted []string
	// template is the last one asked for over the websocket.
	template string
}

func newFakeAdminHA(t *testing.T, admins map[string]bool, render string) *fakeAdminHA {
	f := &fakeAdminHA{asked: map[string]int{}}
	up := websocket.Upgrader{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path == "/api/websocket" {
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer c.Close()
			_ = c.WriteJSON(map[string]string{"type": "auth_required"})
			var auth map[string]string
			if c.ReadJSON(&auth) != nil {
				return
			}
			token = auth["access_token"]
			_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
			for {
				var cmd map[string]any
				if c.ReadJSON(&cmd) != nil {
					return
				}
				kind, _ := cmd["type"].(string)
				f.count("ws " + kind)
				switch kind {
				case "auth/current_user":
					_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": true,
						"result": map[string]any{"id": "user-1", "name": "Devices", "is_owner": false, "is_admin": admins[token]}})
				case "render_template":
					f.mu.Lock()
					f.template, _ = cmd["template"].(string)
					f.mu.Unlock()
					// As Home Assistant sends it: the subscription taken, a warning the template's
					// rendering logged, and the rendering.
					_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": true, "result": nil})
					_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "event",
						"event": map[string]any{"error": "'x' is undefined", "level": "WARNING"}})
					_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "event",
						"event": map[string]any{"result": render, "listeners": map[string]any{"all": true}}})
				default:
					_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": false,
						"error": map[string]string{"code": "unknown_command", "message": kind}})
				}
			}
		}
		f.count(r.Method + " " + r.URL.Path)
		admin := admins[token]
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/template":
			if !admin {
				f.strike()
				http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(render))
		case r.Method == "GET" && r.URL.Path == "/api/states":
			// As a Home Assistant does when one entity's state cannot be put into JSON (#985).
			http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
		case r.Method == "GET" && r.URL.Path == "/api/config/config_entries/entry":
			_, _ = w.Write([]byte(`[{"entry_id":"esp1","domain":"esphome"},{"entry_id":"esp2","domain":"esphome"}]`))
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/config/config_entries/entry/"):
			if !admin {
				f.strike()
				http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
				return
			}
			f.mu.Lock()
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/api/config/config_entries/entry/"))
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"require_restart":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	return f
}

func (f *fakeAdminHA) count(what string) {
	f.mu.Lock()
	f.asked[what]++
	f.mu.Unlock()
}

func (f *fakeAdminHA) strike() {
	f.mu.Lock()
	f.strikes++
	f.mu.Unlock()
}

func (f *fakeAdminHA) times(what string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked[what]
}

func (f *fakeAdminHA) struck() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.strikes
}

// A template renders for a token whose user is not an administrator, over the websocket, and REST's
// /api/template, whose refusal Home Assistant counts as a failed login, is never asked (#796).
func TestRenderNeedsNoAdministrator(t *testing.T) {
	f := newFakeAdminHA(t, nil, "assist_satellite.kitchen")
	defer f.Close()
	c := newClient(f.URL, "user")

	for range 3 {
		got, err := c.Render("{{ 'x' }}")
		if err != nil {
			t.Fatal(err)
		}
		if got != "assist_satellite.kitchen" {
			t.Errorf("rendered %q", got)
		}
	}
	if n := f.times("POST /api/template"); n != 0 {
		t.Errorf("REST's /api/template asked %d times", n)
	}
	if f.struck() != 0 || c.Refused() {
		t.Errorf("%d strikes, refused %v", f.struck(), c.Refused())
	}
}

// A template that fails says so at once, rather than leaving the caller waiting for a rendering that
// will not come.
func TestRenderFailingSaysSo(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]string
		_ = c.ReadJSON(&auth)
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		var cmd map[string]any
		if c.ReadJSON(&cmd) != nil {
			return
		}
		if cmd["report_errors"] != true {
			t.Errorf("errors not asked for: %v", cmd)
		}
		_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": true, "result": nil})
		_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "event",
			"event": map[string]any{"error": "TemplateSyntaxError: unexpected '}'", "level": "ERROR"}})
		_ = c.ReadJSON(&cmd) // held open: only the error ends the wait
	}))
	defer srv.Close()
	c := newClient(srv.URL, "user")
	if _, err := c.Render("{{ }"); err == nil || !strings.Contains(err.Error(), "TemplateSyntaxError") {
		t.Errorf("err = %v", err)
	}
}

// Without an administrator, a reset asks Home Assistant once whose token it has, which nothing counts
// against, and then neither renders nor deletes: each refusal would be a strike toward a ban (#796).
// Asked again it does not even ask; new access is asked about afresh, and an administrator's deletes.
func TestRemoveOwnEntryWithoutAdministrator(t *testing.T) {
	was := Path
	Path = filepath.Join(t.TempDir(), "hass.json")
	t.Cleanup(func() { Path = was })
	f := newFakeAdminHA(t, map[string]bool{"admin": true}, "esp1,ma1")
	defer f.Close()
	c := newClient(f.URL, "user")

	for range 2 {
		if _, err := c.RemoveOwnEntry(context.Background(), "aa:bb:cc:dd:ee:01"); !errors.Is(err, ErrNeedsAdmin) {
			t.Fatalf("err = %v, want ErrNeedsAdmin", err)
		}
	}
	if n := f.times("ws auth/current_user"); n != 1 {
		t.Errorf("asked who the user is %d times, want once for the token", n)
	}
	if f.struck() != 0 || len(f.deleted) != 0 || f.times("ws render_template") != 0 {
		t.Errorf("%d strikes, deleted %v, rendered %d times", f.struck(), f.deleted, f.times("ws render_template"))
	}

	if err := c.Set(f.URL, "admin"); err != nil {
		t.Fatal(err)
	}
	n, err := c.RemoveOwnEntry(context.Background(), "aa:bb:cc:dd:ee:01")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(f.deleted) != 1 || f.deleted[0] != "esp1" {
		t.Errorf("deleted %v (%d); want only esp1", f.deleted, n)
	}
	if got := f.times("ws auth/current_user"); got != 2 {
		t.Errorf("the new token was not asked about: %d", got)
	}
	if f.struck() != 0 || f.times("POST /api/template") != 0 {
		t.Errorf("%d strikes, REST template %d", f.struck(), f.times("POST /api/template"))
	}
}

// What only an administrator may do, refused over REST, is a strike: it is asked once for the access
// and not again, not renewed and retried for a sign-in (a second strike), and not taken for the token
// being refused. New access asks again.
func TestAdminOnlyRefusedIsNotAskedAgain(t *testing.T) {
	was := Path
	Path = filepath.Join(t.TempDir(), "hass.json")
	t.Cleanup(func() { Path = was })
	f := newFakeAdminHA(t, map[string]bool{"admin": true}, "")
	defer f.Close()
	c := newClient(f.URL, "user")
	c.acc.Refresh, c.acc.ClientID = "refresh", f.URL+"/"
	c.acc.Expires = time.Now().Add(time.Hour)

	for range 3 {
		if _, err := c.doContext(context.Background(), "DELETE", "/api/config/config_entries/entry/esp1", nil); !errors.Is(err, ErrNeedsAdmin) {
			t.Fatalf("err = %v, want ErrNeedsAdmin", err)
		}
	}
	if s := f.struck(); s != 1 {
		t.Errorf("%d strikes, want the one", s)
	}
	if n := f.times("POST /auth/token"); n != 0 {
		t.Errorf("renewed %d times for a refusal that was not about the token", n)
	}
	if c.Refused() {
		t.Error("a token that works was taken for refused")
	}

	if err := c.Set(f.URL, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.doContext(context.Background(), "DELETE", "/api/config/config_entries/entry/esp1", nil); err != nil {
		t.Fatal(err)
	}
	if f.struck() != 1 || len(f.deleted) != 1 {
		t.Errorf("%d strikes, deleted %v", f.struck(), f.deleted)
	}
}
