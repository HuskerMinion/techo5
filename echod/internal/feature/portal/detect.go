package portal

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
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

// newChecker is a look at url with a client of its own: no redirect is followed (the redirect is the
// answer), no connection is kept for the next look (a network's answer changes when somebody signs in,
// and a kept connection would carry the old one), no proxy is asked, and nothing waits longer than
// checkTimeout.
func newChecker(url string) func(context.Context) verdict {
	client := &http.Client{
		Timeout: checkTimeout,
		Transport: &http.Transport{
			Proxy:             nil,
			DialContext:       (&net.Dialer{Timeout: checkTimeout}).DialContext,
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context) verdict { return look(ctx, client, url) }
}

// look asks url once and says what the answer means.
func look(ctx context.Context, client *http.Client, url string) verdict {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return unknown
	}
	resp, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	// A little of the body, to tell an empty 200 from a page; never more.
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	return judge(resp.StatusCode, n)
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
