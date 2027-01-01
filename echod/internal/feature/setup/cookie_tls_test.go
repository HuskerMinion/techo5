package setup

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// viaTLS is a request as it reaches the setup page on the TLS port.
func viaTLS(r *http.Request) *http.Request {
	r.TLS = &tls.ConnectionState{HandshakeComplete: true}
	return r
}

// A browser let in over HTTPS gets a cookie of its own name, Secure, and a browser let in over plain
// HTTP keeps the plain one: once HTTPS falls back to plain HTTP the browser's Secure cookie can't stand
// in the way of being let in again, and over HTTPS only the HTTPS name is read (the token store behind
// both names is one).
func TestTheHTTPSSessionHasACookieOfItsOwn(t *testing.T) {
	f := build()
	f.Open()

	w := httptest.NewRecorder()
	f.serve(w, viaTLS(httptest.NewRequest(http.MethodPost, "/setup/wait", nil)))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("asking over HTTPS: %d %s", w.Code, strings.TrimSpace(w.Body.String()))
	}
	var secure *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			t.Errorf("asking over HTTPS handed out the plain cookie %q", c.Name)
		}
		if c.Name == cookieTLS {
			secure = c
		}
	}
	if secure == nil || !secure.Secure {
		t.Fatalf("asking over HTTPS: cookie %+v, want %s and Secure", secure, cookieTLS)
	}
	f.button(buttons.Event{Name: buttons.Action, Kind: buttons.Tap})

	in := func(tlsOn bool, c *http.Cookie) bool {
		r := httptest.NewRequest(http.MethodGet, "/setup", nil)
		if tlsOn {
			r = viaTLS(r)
		}
		r.AddCookie(c)
		return f.letInRequest(r)
	}
	if !in(true, secure) {
		t.Error("the HTTPS cookie does not open the page over HTTPS")
	}
	plainSent := &http.Cookie{Name: cookieName, Value: secure.Value}
	if in(true, plainSent) {
		t.Error("a plain cookie with the same session opens the page over HTTPS")
	}

	// A browser asking over plain HTTP afterwards gets the plain cookie, whatever it holds for HTTPS.
	plain := ask(t, f)
	if plain.Secure || plain.Name != cookieName {
		t.Errorf("asking over plain HTTP: cookie %s secure=%v, want %s not Secure", plain.Name, plain.Secure, cookieName)
	}
}
