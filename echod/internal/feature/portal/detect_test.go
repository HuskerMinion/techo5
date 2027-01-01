package portal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A network that answers with a page sending the browser on (Omada's 200 with a script), in place of a
// redirect: the host it sends to is the sign-in page's all the same.
func TestPageThatSendsOn(t *testing.T) {
	omada := `<html><head></head><body><script type="text/javascript" language="javascript">` +
		`top.location.href="https://192.0.2.2:8843/portal/abc?cid=02-00-00-00-00-01&t=1";</script></body></html>`
	omadaHTTP := `<html><head></head><body><script type="text/javascript" language="javascript">` +
		`top.location.href="http://192.0.2.2:8088/portal/entry?cid=02-00-00-00-00-01&ap=02-00-00-00-00-02&t=1";</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(omada))
	}))
	defer srv.Close()
	if got := newChecker(srv.URL)(context.Background()); got.v != signIn || got.host != "192.0.2.2" || got.port != 8843 || !got.page {
		t.Errorf("Omada's page: %+v", got)
	}
	type at struct {
		host string
		port int
	}
	for body, want := range map[string]at{
		omada:     {"192.0.2.2", 8843},
		omadaHTTP: {"192.0.2.2", 8088},
		`<script>window.location = 'http://login.example.invalid/x';</script>`:                {"login.example.invalid", 80},
		`<script>location.replace("https://wifi.example.invalid:8443/p")</script>`:            {"wifi.example.invalid", 8443},
		`<meta http-equiv="refresh" content="0; url=http://198.51.100.7/login">`:              {"198.51.100.7", 80},
		`<META HTTP-EQUIV=Refresh CONTENT="0;URL=http://portal.example.invalid/">`:            {"portal.example.invalid", 80},
		`<html><body>Welcome. <a href="http://example.invalid/terms">Terms</a></body></html>`: {},
		`<script>location.href = "/relative/page";</script>`:                                  {},
		// JSON's escaped slashes, as inline scripts often carry addresses.
		`<script>var c={"u":"x"};window.location.assign("https:\/\/portal.example.invalid\/a?b=1")</script>`: {"portal.example.invalid", 443},
		`<meta content="0;url=http://198.51.100.8/" http-equiv="refresh">`:                                   {"198.51.100.8", 80},
		// Not a page sending the browser on: a link's query, an attribute, a user name before the host, a
		// port that is no port.
		`<a href="/x?location=http://10.0.0.5/">x</a>`:                                         {},
		`<div data-geolocation="http://192.168.1.10/"></div>`:                                  {},
		`<script>location.href="http://evil@192.168.1.20/";</script>`:                          {},
		`<script>var u="/x?location=http://10.0.0.5/"; a.location="http://10.0.0.6/"</script>`: {},
		`<script>geolocation = "http://10.0.0.7/"</script>`:                                    {},
		`<p>location.href="http://10.0.0.8/"</p>`:                                              {},
		`<meta name="refresh" content="0;url=http://10.0.0.9/">`:                               {},
		`<meta http-equiv="refresh" data-content="0;url=http://10.0.0.10/">`:                   {},
		`<script>location.href="http://10.0.0.11:0/";</script>`:                                {},
		`<script>location.href="http://10.0.0.12:70000/";</script>`:                            {},
	} {
		if h, port := pageSendsTo([]byte(body)); h != want.host || port != want.port {
			t.Errorf("pageSendsTo(%q) = %q %d, want %+v", body, h, port, want)
		}
	}
	// A redirect's port is its own, else its scheme's; one to anything but http or https is no host.
	for loc, want := range map[string]at{
		"http://192.0.2.2:8088/portal/entry": {"192.0.2.2", 8088},
		"https://portal.example.invalid/":    {"portal.example.invalid", 443},
		"http://portal.example.invalid/":     {"portal.example.invalid", 80},
		"ftp://portal.example.invalid/":      {},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusFound)
		}))
		got := newChecker(srv.URL)(context.Background())
		srv.Close()
		if got.v != signIn || got.host != want.host || got.port != want.port || got.page {
			t.Errorf("redirect to %s: %+v", loc, got)
		}
	}
}
