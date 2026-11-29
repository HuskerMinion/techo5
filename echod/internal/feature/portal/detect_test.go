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
	if got := newChecker(srv.URL)(context.Background()); got.v != signIn || got.host != "192.0.2.2" || !got.page {
		t.Errorf("Omada's page: %+v", got)
	}
	for body, want := range map[string]string{
		omada:     "192.0.2.2",
		omadaHTTP: "192.0.2.2",
		`<script>window.location = 'http://login.example.invalid/x';</script>`:                "login.example.invalid",
		`<script>location.replace("https://wifi.example.invalid:8443/p")</script>`:            "wifi.example.invalid",
		`<meta http-equiv="refresh" content="0; url=http://198.51.100.7/login">`:              "198.51.100.7",
		`<META HTTP-EQUIV=Refresh CONTENT="0;URL=http://portal.example.invalid/">`:            "portal.example.invalid",
		`<html><body>Welcome. <a href="http://example.invalid/terms">Terms</a></body></html>`: "",
		`<script>location.href = "/relative/page";</script>`:                                  "",
		// JSON's escaped slashes, as inline scripts often carry addresses.
		`<script>var c={"u":"x"};window.location.assign("https:\/\/portal.example.invalid\/a?b=1")</script>`: "portal.example.invalid",
		`<meta content="0;url=http://198.51.100.8/" http-equiv="refresh">`:                                   "198.51.100.8",
		// Not a page sending the browser on: a link's query, an attribute, a user name before the host.
		`<a href="/x?location=http://10.0.0.5/">x</a>`:                                         "",
		`<div data-geolocation="http://192.168.1.10/"></div>`:                                  "",
		`<script>location.href="http://evil@192.168.1.20/";</script>`:                          "",
		`<script>var u="/x?location=http://10.0.0.5/"; a.location="http://10.0.0.6/"</script>`: "",
		`<script>geolocation = "http://10.0.0.7/"</script>`:                                    "",
		`<p>location.href="http://10.0.0.8/"</p>`:                                              "",
		`<meta name="refresh" content="0;url=http://10.0.0.9/">`:                               "",
		`<meta http-equiv="refresh" data-content="0;url=http://10.0.0.10/">`:                   "",
	} {
		if got := pageSendsTo([]byte(body)); got != want {
			t.Errorf("pageSendsTo(%q) = %q, want %q", body, got, want)
		}
	}
}
