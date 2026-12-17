package rangefeed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// minHTTPTokenLen is the shortest random URL path token accepted by HTTPTransport.
	// The installer generates 32 random bytes (64 hex characters); 32 characters is
	// the floor for any caller using hex or base64url encoding.
	minHTTPTokenLen = 32
	// maxHTTPTokenLen bounds the token path segment length.
	maxHTTPTokenLen = 128
)

var errNoRedirects = fmt.Errorf("%w: HTTP redirects are not allowed", ErrFormat)

type parsedHTTPURL struct {
	rawURL     string
	dialTarget string
	name       string
}

// ValidateHTTPURL checks that rawURL is a plain http:// URL targeting a
// private-LAN (RFC 1918) or IPv4 link-local literal address, with a random
// token path segment of the form /<token>/<filename> and no userinfo, query,
// or fragment. Loopback addresses are rejected unless ValidateHTTPURLWithLoopback
// is called with allowLoopback=true.
func ValidateHTTPURL(rawURL string) error {
	_, err := parseHTTPURL(rawURL, false)
	return err
}

// ValidateHTTPURLWithLoopback validates rawURL like ValidateHTTPURL, and also
// permits literal 127.0.0.1 when allowLoopback is true (for SSH reverse tunnels).
func ValidateHTTPURLWithLoopback(rawURL string, allowLoopback bool) error {
	_, err := parseHTTPURL(rawURL, allowLoopback)
	return err
}

func parseHTTPURL(rawURL string, allowLoopback bool) (parsedHTTPURL, error) {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return parsedHTTPURL{}, fmt.Errorf("%w: empty or padded HTTP URL", ErrFormat)
	}
	for i := 0; i < len(rawURL); i++ {
		if rawURL[i] < 0x20 || rawURL[i] == 0x7f {
			return parsedHTTPURL{}, fmt.Errorf("%w: control character in URL", ErrFormat)
		}
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return parsedHTTPURL{}, fmt.Errorf("%w: parse URL: %v", ErrFormat, err)
	}
	if u.Scheme != "http" {
		return parsedHTTPURL{}, fmt.Errorf("%w: only http:// URLs are allowed", ErrUnsupported)
	}
	if u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return parsedHTTPURL{}, fmt.Errorf("%w: URL must not contain userinfo, query, or fragment", ErrFormat)
	}
	if u.Host == "" {
		return parsedHTTPURL{}, fmt.Errorf("%w: missing URL host", ErrFormat)
	}

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if strings.Contains(u.Host, ":") {
			return parsedHTTPURL{}, fmt.Errorf("%w: invalid host:port %q", ErrFormat, u.Host)
		}
		port = "80"
	} else {
		p, ok := parsePort(port)
		if !ok {
			return parsedHTTPURL{}, fmt.Errorf("%w: invalid port %q", ErrFormat, port)
		}
		port = strconv.Itoa(p)
	}

	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() || addr.Zone() != "" {
		return parsedHTTPURL{}, fmt.Errorf("%w: URL host must be a literal IPv4 address", ErrUnsupported)
	}
	if !isAllowedLANIPv4(addr) && !(allowLoopback && isLoopbackTunnelIPv4(addr)) {
		if allowLoopback {
			return parsedHTTPURL{}, fmt.Errorf("%w: URL host %s is not 127.0.0.1 or a private-LAN/link-local IPv4 address", ErrUnsupported, addr)
		}
		return parsedHTTPURL{}, fmt.Errorf("%w: URL host %s is not a private-LAN or link-local IPv4 address", ErrUnsupported, addr)
	}

	// Reject any percent-encoding or traversal in the path.
	if u.RawPath != "" || strings.Contains(rawURL, "%") || !strings.HasPrefix(u.Path, "/") {
		return parsedHTTPURL{}, fmt.Errorf("%w: URL path must be a plain /<token>/<filename> path", ErrFormat)
	}
	segs := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segs) != 2 {
		return parsedHTTPURL{}, fmt.Errorf("%w: URL path must be /<token>/<filename>", ErrFormat)
	}
	tok, name := segs[0], segs[1]
	if !isValidHTTPToken(tok) {
		return parsedHTTPURL{}, fmt.Errorf("%w: URL path missing valid token segment", ErrFormat)
	}
	if !isValidHTTPFilename(name) {
		return parsedHTTPURL{}, fmt.Errorf("%w: invalid filename %q in URL path", ErrFormat, name)
	}

	dialTarget := net.JoinHostPort(addr.String(), port)
	hostHeader := addr.String()
	if u.Port() != "" {
		hostHeader = dialTarget
	}
	canonical := "http://" + hostHeader + "/" + tok + "/" + name
	return parsedHTTPURL{
		rawURL:     canonical,
		dialTarget: dialTarget,
		name:       name,
	}, nil
}

func isAllowedLANIPv4(addr netip.Addr) bool {
	if !addr.Is4() {
		return false
	}
	b := addr.As4()
	switch {
	case b[0] == 10: // 10.0.0.0/8 (RFC 1918)
		return true
	case b[0] == 172 && b[1] >= 16 && b[1] <= 31: // 172.16.0.0/12 (RFC 1918)
		return true
	case b[0] == 192 && b[1] == 168: // 192.168.0.0/16 (RFC 1918)
		return true
	case b[0] == 169 && b[1] == 254: // 169.254.0.0/16 (RFC 3927 link-local)
		return true
	default:
		return false
	}
}

func isLoopbackTunnelIPv4(addr netip.Addr) bool {
	return addr == netip.AddrFrom4([4]byte{127, 0, 0, 1})
}

func parsePort(s string) (int, bool) {
	if s == "" || len(s) > 5 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

func isValidHTTPToken(tok string) bool {
	if len(tok) < minHTTPTokenLen || len(tok) > maxHTTPTokenLen {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isValidHTTPFilename(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return path.Base("/"+name) == name
}

// HTTPTransport implements Transport over plain HTTP byte-range requests to a
// single token-gated file on a private-LAN or link-local IPv4 host.
//
// It probes file size with HEAD (accepting 200 with Content-Length or 206 with
// Content-Range) and fetches every block with GET + Range, requiring HTTP 206
// Partial Content and an exact Content-Range match. Redirects are refused,
// proxies are bypassed, compression is disabled, and each request is bounded
// to reqTimeout (default DefaultRequestTimeout, 30 s).
type HTTPTransport struct {
	url        string
	name       string
	size       int64
	reqTimeout time.Duration
	client     *http.Client
	transport  *http.Transport
}

// NewHTTPTransport validates rawURL, probes the remote file's length with HEAD,
// and returns an HTTPTransport ready to back a Source.
// If reqTimeout is zero, DefaultRequestTimeout (30 s) is used.
func NewHTTPTransport(ctx context.Context, rawURL string, reqTimeout time.Duration) (*HTTPTransport, error) {
	return newHTTPTransport(ctx, rawURL, reqTimeout, false)
}

func newHTTPTransport(ctx context.Context, rawURL string, reqTimeout time.Duration, allowLoopback bool) (*HTTPTransport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reqTimeout < 0 {
		return nil, fmt.Errorf("%w: negative request timeout", ErrLimit)
	}
	if reqTimeout == 0 {
		reqTimeout = DefaultRequestTimeout
	}

	parsed, err := parseHTTPURL(rawURL, allowLoopback)
	if err != nil {
		return nil, err
	}

	dialer := &net.Dialer{
		Timeout:   reqTimeout,
		KeepAlive: 30 * time.Second,
	}
	dialTarget := parsed.dialTarget
	httpTr := &http.Transport{
		Proxy: nil, // never send LAN requests through an environment proxy
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(dialCtx, "tcp4", dialTarget)
		},
		DisableCompression:    true, // keep byte ranges and Content-Length exact
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: reqTimeout,
	}
	client := &http.Client{
		Transport: httpTr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errNoRedirects
		},
	}

	t := &HTTPTransport{
		url:        parsed.rawURL,
		name:       parsed.name,
		reqTimeout: reqTimeout,
		client:     client,
		transport:  httpTr,
	}

	size, err := t.probe(ctx)
	if err != nil {
		httpTr.CloseIdleConnections()
		return nil, err
	}
	t.size = size
	return t, nil
}

// OpenHTTP validates rawURL, probes the file size via HEAD, and wraps the
// resulting HTTPTransport in a bounded Source and Job ready for upload.Run.
// Loopback URLs are rejected; use OpenHTTPWithLoopback when the URL is reached
// over an explicit SSH reverse tunnel. Callers should defer tr.Close() when done.
func OpenHTTP(ctx context.Context, rawURL string, opts Options) (*Job, *HTTPTransport, error) {
	return openHTTP(ctx, rawURL, opts, false)
}

// OpenHTTPWithLoopback behaves like OpenHTTP, and also permits literal 127.0.0.1
// URLs when allowLoopback is true (for SSH reverse tunnels).
func OpenHTTPWithLoopback(ctx context.Context, rawURL string, opts Options, allowLoopback bool) (*Job, *HTTPTransport, error) {
	return openHTTP(ctx, rawURL, opts, allowLoopback)
}

func openHTTP(ctx context.Context, rawURL string, opts Options, allowLoopback bool) (*Job, *HTTPTransport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tr, err := newHTTPTransport(ctx, rawURL, opts.RequestTimeout, allowLoopback)
	if err != nil {
		return nil, nil, err
	}
	src, err := NewSource(ctx, tr, tr.Size(), opts)
	if err != nil {
		tr.Close()
		return nil, nil, err
	}
	return &Job{
		Name:   tr.Name(),
		Size:   tr.Size(),
		Source: src,
	}, tr, nil
}

// Size returns the remote file's probed size in bytes.
func (t *HTTPTransport) Size() int64 {
	if t == nil {
		return 0
	}
	return t.size
}

// Name returns the filename component of the remote URL.
func (t *HTTPTransport) Name() string {
	if t == nil {
		return ""
	}
	return t.name
}

// Close releases any idle HTTP connections held by the transport.
func (t *HTTPTransport) Close() {
	if t != nil && t.transport != nil {
		t.transport.CloseIdleConnections()
	}
}

// probe issues a HEAD request to discover the remote file's exact size.
// It accepts either HTTP 200 with a valid whole-length Content-Length or
// HTTP 206 with a valid Content-Range header carrying the total length.
func (t *HTTPTransport) probe(ctx context.Context) (int64, error) {
	reqCtx, cancel := context.WithTimeout(ctx, t.reqTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, t.url, nil)
	if err != nil {
		return 0, fmt.Errorf("%w: build HEAD request: %v", ErrFormat, err)
	}
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := t.client.Do(req)
	if err != nil {
		return 0, mapHTTPClientErr(ctx, reqCtx, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "none") {
			return 0, fmt.Errorf("%w: server does not support byte ranges", ErrUnsupported)
		}
		if resp.ContentLength < 0 {
			return 0, fmt.Errorf("%w: HEAD 200 missing Content-Length", ErrFormat)
		}
		if resp.ContentLength > MaxFileSize {
			return 0, fmt.Errorf("%w: file size %d exceeds max %d", ErrLimit, resp.ContentLength, MaxFileSize)
		}
		return resp.ContentLength, nil

	case http.StatusPartialContent:
		start, end, total, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil {
			return 0, err
		}
		if total > MaxFileSize {
			return 0, fmt.Errorf("%w: file size %d exceeds max %d", ErrLimit, total, MaxFileSize)
		}
		if start > end || end >= total {
			return 0, fmt.Errorf("%w: invalid Content-Range bounds %d-%d/%d on HEAD 206", ErrFormat, start, end, total)
		}
		return total, nil

	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, fmt.Errorf("%w: HTTP %d", ErrAuth, resp.StatusCode)
	case http.StatusNotFound, http.StatusGone:
		return 0, fmt.Errorf("%w: HTTP %d", ErrNotFound, resp.StatusCode)
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return 0, errNoRedirects
		}
		return 0, fmt.Errorf("%w: unexpected HTTP %d on HEAD", ErrFormat, resp.StatusCode)
	}
}

// Request fetches the exact byte range [off, off+n) via HTTP GET with a Range
// header. Only HTTP 206 Partial Content with an exact Content-Range match is
// accepted; HTTP 200, redirects, and short or oversize replies are rejected.
func (t *HTTPTransport) Request(ctx context.Context, off, n int64) ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: nil HTTP transport", ErrFormat)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if off < 0 || n < 0 {
		return nil, fmt.Errorf("%w: negative range (%d, %d)", ErrFormat, off, n)
	}
	if n == 0 {
		return []byte{}, nil
	}
	if n > DefaultMaxCoalesce {
		return nil, fmt.Errorf("%w: range length %d exceeds max %d", ErrLimit, n, DefaultMaxCoalesce)
	}
	if off >= t.size || n > t.size-off {
		return nil, fmt.Errorf("%w: range [%d, %d) out of bounds for size %d", ErrFormat, off, off+n, t.size)
	}

	end := off + n - 1
	reqCtx, cancel := context.WithTimeout(ctx, t.reqTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, t.url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build GET request: %v", ErrFormat, err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, mapHTTPClientErr(ctx, reqCtx, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		// Validated below.
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("%w: HTTP %d", ErrAuth, resp.StatusCode)
	case http.StatusNotFound, http.StatusGone:
		return nil, fmt.Errorf("%w: HTTP %d", ErrNotFound, resp.StatusCode)
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, errNoRedirects
		}
		return nil, fmt.Errorf("%w: expected HTTP 206 Partial Content, got %d", ErrFormat, resp.StatusCode)
	}

	start, gotEnd, total, err := parseContentRange(resp.Header.Get("Content-Range"))
	if err != nil {
		return nil, err
	}
	if start != off || gotEnd != end || total != t.size {
		return nil, fmt.Errorf("%w: Content-Range mismatch: got bytes %d-%d/%d, want bytes %d-%d/%d",
			ErrFormat, start, gotEnd, total, off, end, t.size)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != n {
		return nil, fmt.Errorf("%w: Content-Length mismatch: got %d, want %d", ErrFormat, resp.ContentLength, n)
	}

	// Read up to n+1 bytes so an oversize reply is caught without unbounded reads.
	buf := make([]byte, int(n)+1)
	got, err := io.ReadFull(resp.Body, buf)
	switch {
	case err == nil:
		return nil, fmt.Errorf("%w: oversize HTTP range reply (exceeded %d bytes)", ErrFormat, n)
	case errors.Is(err, io.ErrUnexpectedEOF):
		if int64(got) != n {
			return nil, fmt.Errorf("%w: short HTTP range reply: got %d bytes, want %d", ErrFormat, got, n)
		}
		return buf[:n], nil
	case errors.Is(err, io.EOF):
		return nil, fmt.Errorf("%w: empty HTTP range reply: got 0 bytes, want %d", ErrFormat, n)
	default:
		return nil, mapHTTPClientErr(ctx, reqCtx, err)
	}
}

// parseContentRange strictly parses an HTTP Content-Range header of the form
// "bytes <start>-<end>/<total>" with non-negative decimal integers.
func parseContentRange(hdr string) (start, end, total int64, err error) {
	if !strings.HasPrefix(hdr, "bytes ") {
		return 0, 0, 0, fmt.Errorf("%w: missing or malformed Content-Range %q", ErrFormat, hdr)
	}
	rest := hdr[len("bytes "):]
	rangePart, totalPart, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, 0, 0, fmt.Errorf("%w: malformed Content-Range %q", ErrFormat, hdr)
	}
	startPart, endPart, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, 0, 0, fmt.Errorf("%w: malformed Content-Range %q", ErrFormat, hdr)
	}
	start, ok = parseStrictInt64(startPart)
	if !ok {
		return 0, 0, 0, fmt.Errorf("%w: invalid Content-Range start %q", ErrFormat, hdr)
	}
	end, ok = parseStrictInt64(endPart)
	if !ok {
		return 0, 0, 0, fmt.Errorf("%w: invalid Content-Range end %q", ErrFormat, hdr)
	}
	total, ok = parseStrictInt64(totalPart)
	if !ok {
		return 0, 0, 0, fmt.Errorf("%w: invalid Content-Range total %q", ErrFormat, hdr)
	}
	if start > end || end >= total {
		return 0, 0, 0, fmt.Errorf("%w: out-of-order Content-Range %q", ErrFormat, hdr)
	}
	return start, end, total, nil
}

func parseStrictInt64(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

func mapHTTPClientErr(parentCtx, reqCtx context.Context, err error) error {
	if errors.Is(err, ErrFormat) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuth) || errors.Is(err, ErrLimit) {
		return err
	}
	if parentErr := parentCtx.Err(); parentErr != nil {
		if errors.Is(parentErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrTimeout, parentErr)
		}
		return parentErr
	}
	if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrTimeout, context.DeadlineExceeded)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("%w: %w", ErrTimeout, err)
	}
	return fmt.Errorf("rangefeed: http transport: %w", err)
}
