package portal

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/useragent"
)

// checkURL is the address a network that lets the device on answers with nothing: 204 No Content, from
// the server phones ask for the same thing. Plain HTTP on purpose: a network that wants a sign-in
// answers it with its own page, or a redirect to one, and could not do that to HTTPS without a
// certificate warning. A variable, for the tests.
var checkURL = "http://connectivitycheck.gstatic.com/generate_204"

// verdict is what one look at checkURL found.
type verdict int

const (
	// unknown is no answer at all: no route yet, no name, a timeout. Nothing is concluded from it.
	unknown verdict = iota
	// online is the 204: the network lets the device on.
	online
	// signIn is any other answer: a page, a redirect to one, an error page. The network wants
	// somebody to sign in on a web page before it lets the device on.
	signIn
)

func (v verdict) String() string {
	switch v {
	case online:
		return "online"
	case signIn:
		return "sign-in"
	}
	return "unknown"
}

// checkTimeout is how long a look waits for the answer.
const checkTimeout = 8 * time.Second

// answer is what one look found: the verdict, and for a redirect, the host it sends to (the sign-in
// page's, which the hotspot's phones have to reach) and on which port. The redirect is never followed
// from here.
type answer struct {
	v    verdict
	host string // a name or an address, without a port; empty when the answer was no redirect
	port int    // the port the address names, else its scheme's (80 for http, 443 for https)
	page bool   // host is from a page that sends the browser on, not from a redirect
}

// newChecker is a look at url with a client of its own: no redirect is followed (the redirect is the
// answer), no connection is kept for the next look (a network's answer changes when somebody signs in,
// and a kept connection would carry the old one), no proxy is asked, nothing waits longer than
// checkTimeout, and the request names the device as every other it makes does.
func newChecker(url string) func(context.Context) answer {
	client := &http.Client{
		Timeout: checkTimeout,
		// Not wrapped with tlsskip: captive-portal detection must see the network's real certificate.
		Transport: useragent.Transport(&http.Transport{
			Proxy:             nil,
			DialContext:       (&net.Dialer{Timeout: checkTimeout}).DialContext,
			DisableKeepAlives: true,
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context) answer { return look(ctx, client, url) }
}

// look asks url once and says what the answer means.
func look(ctx context.Context, client *http.Client, url string) answer {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return answer{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}
	}
	defer resp.Body.Close()
	// A little of the body, to tell an empty 200 from a page and to find where a page that sends the
	// browser on sends it; never more.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxPage))
	a := answer{v: judge(resp.StatusCode, int64(len(body)))}
	if a.v != signIn {
		return a
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if u, err := resp.Location(); err == nil && u.User == nil {
			if port := portOf(u); port != 0 {
				a.host, a.port = u.Hostname(), port
			}
		}
	}
	if a.host == "" {
		a.host, a.port = pageSendsTo(body)
		a.page = a.host != ""
	}
	return a
}

// maxPage is how much of an answer's page is read.
const maxPage = 8 << 10

// A page sends the browser on by itself, as a network's answer often does in place of a redirect
// (TP-Link Omada's is a 200 with `top.location.href="…"`), in one of two ways: a script that sets the
// location, or a meta refresh. Nothing else on a page counts: not a link, not an attribute or a query
// parameter that happens to say location, not an address anywhere in the text. Only an absolute http or
// https address, with no user name in it, is taken.
var (
	// scriptElem is a script element's text, to its end or to the end of what was read.
	scriptElem = regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)(?:</script\s*>|\z)`)
	// setsLocation is a script setting the location, as a whole word: `location`, `top.location.href`,
	// `window.location.replace(` and the like, with nothing before it that would make it part of another
	// name, a property of something else or a query parameter. The address is in quotes, as it is in a
	// script.
	setsLocation = regexp.MustCompile(`(?i)(?:^|[^\w.\-?&=$])(?:(?:window|top|self|parent|document)\.)?location(?:(?:\.href)?\s*=\s*|\.(?:replace|assign)\(\s*)["'\x60](https?://[^"'\x60\s<>()\\;]+)`)
	// metaTag is one meta tag; refreshes is whether it is a refresh, and refreshTo where it refreshes to.
	metaTag   = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	refreshes = regexp.MustCompile(`(?i)\shttp-equiv\s*=\s*["']?refresh\b`)
	refreshTo = regexp.MustCompile(`(?i)\scontent\s*=\s*["']?[^"'>]*?(?:^|[;,\s"'])url\s*=\s*['"]?(https?://[^"'\s<>]+)`)
)

// pageSendsTo is the host a page sends the browser to by itself, and its port, or empty. Inside a
// script, JSON's `\/` is read as the `/` it stands for, since inline scripts often carry their addresses
// so.
func pageSendsTo(body []byte) (string, int) {
	for _, m := range scriptElem.FindAllSubmatch(body, -1) {
		text := bytes.ReplaceAll(m[1], []byte(`\/`), []byte(`/`))
		for _, l := range setsLocation.FindAllSubmatch(text, -1) {
			if h, port := hostOf(l[1]); h != "" {
				return h, port
			}
		}
	}
	for _, tag := range metaTag.FindAll(body, -1) {
		if !refreshes.Match(tag) {
			continue
		}
		if m := refreshTo.FindSubmatch(tag); m != nil {
			if h, port := hostOf(m[1]); h != "" {
				return h, port
			}
		}
	}
	return "", 0
}

// hostOf is the host of an absolute http or https address and its port, or empty: for anything else,
// and for an address with a user name before its host (`http://name@host/`), which a page has no need
// of and is only there to mislead.
func hostOf(raw []byte) (string, int) {
	u, err := url.Parse(string(raw))
	if err != nil || u.User != nil {
		return "", 0
	}
	port := portOf(u)
	if port == 0 {
		return "", 0
	}
	return u.Hostname(), port
}

// portOf is the port an http or https address is reached on: the one it names, else its scheme's. 0
// for any other scheme and for a port that is no port.
func portOf(u *url.URL) int {
	if u.Scheme != "http" && u.Scheme != "https" {
		return 0
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return 0
		}
		return n
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// judge is what an answer with this status and this much body means. A 200 with nothing in it is taken
// as the 204 it stands for, as phones take it: some networks' proxies rewrite one into the other.
func judge(status int, body int64) verdict {
	switch {
	case status == http.StatusNoContent:
		return online
	case status == http.StatusOK && body == 0:
		return online
	}
	return signIn
}
