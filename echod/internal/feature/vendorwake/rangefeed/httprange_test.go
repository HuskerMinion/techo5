package rangefeed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testHTTPToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newRangeTestServer(t *testing.T, token, filename string, data []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	wantPath := "/" + token + "/" + filename
	var reqCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if r.URL.Path != wantPath {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			rng := r.Header.Get("Range")
			if !strings.HasPrefix(rng, "bytes=") {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			a, b, ok := strings.Cut(strings.TrimPrefix(rng, "bytes="), "-")
			if !ok {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start, err1 := strconv.ParseInt(a, 10, 64)
			end, err2 := strconv.ParseInt(b, 10, 64)
			if err1 != nil || err2 != nil || start < 0 || end < start || end >= int64(len(data)) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			chunk := data[start : end+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(chunk)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqCount
}

func TestValidateHTTPURL(t *testing.T) {
	// Private-range classification is what this checks: these are range boundaries, not hosts (fixture-address exception).
	validPrivateRanges := []string{
		"http://10.0.0.1:8080/" + testHTTPToken + "/p21-system.img",
		"http://10.255.255.254/" + testHTTPToken + "/p21-system.img",
		"http://172.16.0.1:12345/" + testHTTPToken + "/p21-system.img",
		"http://172.31.255.254:9000/" + testHTTPToken + "/p21-system.img",
		"http://192.168.0.1:40000/" + testHTTPToken + "/p21-system.img",
		"http://169.254.0.1:8080/" + testHTTPToken + "/p21-system.img",
	}
	for _, u := range validPrivateRanges {
		if err := ValidateHTTPURL(u); err != nil {
			t.Errorf("ValidateHTTPURL(%q) unexpected error: %v", u, err)
		}
	}

	invalid := []struct {
		name    string
		rawURL  string
		wantErr error
	}{
		{"empty", "", ErrFormat},
		{"public RFC5737 IP refused", "http://198.51.100.10:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"public 8.8.8.8 refused", "http://8.8.8.8:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		// Private-range classification is what this checks: these are range boundaries, not hosts (fixture-address exception).
		{"below 172.16 refused", "http://172.15.255.254:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"above 172.31 refused", "http://172.32.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"CGNAT refused", "http://100.64.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"loopback refused by default", "http://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"zero address refused", "http://0.0.0.0:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"hostname refused", "http://example.com:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"localhost hostname refused", "http://localhost:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"IPv6 loopback refused", "http://[::1]:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"IPv6 link-local refused", "http://[fe80::1]:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"IPv4-mapped IPv6 refused", "http://[::ffff:198.51.100.5]:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateHTTPURL(tc.rawURL)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateHTTPURL(%q) = %v, want %v", tc.rawURL, err, tc.wantErr)
			}
		})
	}

	// URL-shape cases: the host only needs to be accepted, so they use loopback.
	invalidShape := []struct {
		name    string
		rawURL  string
		wantErr error
	}{
		{"padded whitespace", " http://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrFormat},
		{"https refused", "https://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"ftp refused", "ftp://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrUnsupported},
		{"missing token path", "http://127.0.0.1:8080/p21-system.img", ErrFormat},
		{"root path only", "http://127.0.0.1:8080/", ErrFormat},
		{"short token refused", "http://127.0.0.1:8080/tooshort/p21-system.img", ErrFormat},
		{"bad token characters", "http://127.0.0.1:8080/0123456789abcdef0123456789abcdef.bad/p21-system.img", ErrFormat},
		{"extra path segment", "http://127.0.0.1:8080/" + testHTTPToken + "/sub/p21-system.img", ErrFormat},
		{"empty filename", "http://127.0.0.1:8080/" + testHTTPToken + "/", ErrFormat},
		{"dotdot filename", "http://127.0.0.1:8080/" + testHTTPToken + "/..", ErrFormat},
		{"percent encoding refused", "http://127.0.0.1:8080/" + testHTTPToken + "/p21%2Dsystem.img", ErrFormat},
		{"userinfo refused", "http://user:pass@127.0.0.1:8080/" + testHTTPToken + "/p21-system.img", ErrFormat},
		{"query string refused", "http://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img?x=1", ErrFormat},
		{"fragment refused", "http://127.0.0.1:8080/" + testHTTPToken + "/p21-system.img#frag", ErrFormat},
		{"zero port refused", "http://127.0.0.1:0/" + testHTTPToken + "/p21-system.img", ErrFormat},
		{"oversize port refused", "http://127.0.0.1:70000/" + testHTTPToken + "/p21-system.img", ErrFormat},
		{"empty port refused", "http://127.0.0.1:/" + testHTTPToken + "/p21-system.img", ErrFormat},
	}
	for _, tc := range invalidShape {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateHTTPURLWithLoopback(tc.rawURL, true)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateHTTPURLWithLoopback(%q, true) = %v, want %v", tc.rawURL, err, tc.wantErr)
			}
		})
	}

	// NewHTTPTransport must refuse public and loopback addresses before dialing.
	if _, err := NewHTTPTransport(context.Background(), "http://198.51.100.10:8080/"+testHTTPToken+"/p21-system.img", 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NewHTTPTransport public IP = %v, want ErrUnsupported", err)
	}
	if _, err := NewHTTPTransport(context.Background(), "http://127.0.0.1:8080/"+testHTTPToken+"/p21-system.img", 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NewHTTPTransport loopback = %v, want ErrUnsupported", err)
	}

	// ValidateHTTPURLWithLoopback permits only 127.0.0.1 when allowLoopback is true.
	loopURL := "http://127.0.0.1:45678/" + testHTTPToken + "/p21-system.img"
	if err := ValidateHTTPURLWithLoopback(loopURL, false); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ValidateHTTPURLWithLoopback(127.0.0.1, false) = %v, want ErrUnsupported", err)
	}
	if err := ValidateHTTPURLWithLoopback(loopURL, true); err != nil {
		t.Fatalf("ValidateHTTPURLWithLoopback(127.0.0.1, true) unexpected error: %v", err)
	}
	for _, bad := range []string{
		"http://127.0.0.2:45678/" + testHTTPToken + "/p21-system.img",
		"http://[::1]:45678/" + testHTTPToken + "/p21-system.img",
		"http://localhost:45678/" + testHTTPToken + "/p21-system.img",
		"http://198.51.100.10:45678/" + testHTTPToken + "/p21-system.img",
		"http://127.0.0.1:45678/p21-system.img",
	} {
		if err := ValidateHTTPURLWithLoopback(bad, true); err == nil {
			t.Errorf("ValidateHTTPURLWithLoopback(%q, true) = nil, want error", bad)
		}
	}
}

func TestHTTPTransportRangeMathAndSource(t *testing.T) {
	data := makeTestBytes(50000)
	srv, _ := newRangeTestServer(t, testHTTPToken, "p21-system.img", data)
	targetURL := srv.URL + "/" + testHTTPToken + "/p21-system.img"

	ctx := context.Background()
	tr, err := newHTTPTransport(ctx, targetURL, 5*time.Second, true)
	if err != nil {
		t.Fatalf("newHTTPTransport: %v", err)
	}
	defer tr.Close()

	if tr.Size() != int64(len(data)) {
		t.Fatalf("Size() = %d, want %d", tr.Size(), len(data))
	}
	if tr.Name() != "p21-system.img" {
		t.Fatalf("Name() = %q, want p21-system.img", tr.Name())
	}

	// Direct range math checks on HTTPTransport.Request.
	cases := []struct {
		off int64
		n   int64
	}{
		{0, 1},
		{0, 0},
		{17, 4096},
		{int64(len(data)) - 1, 1},
		{int64(len(data)) - 513, 513},
		{10000, 16384},
	}
	for _, tc := range cases {
		got, err := tr.Request(ctx, tc.off, tc.n)
		if err != nil {
			t.Fatalf("Request(%d, %d): %v", tc.off, tc.n, err)
		}
		want := data[tc.off : tc.off+tc.n]
		if !bytes.Equal(got, want) {
			t.Fatalf("Request(%d, %d): data mismatch", tc.off, tc.n)
		}
	}

	// Out-of-bounds and negative ranges rejected locally.
	if _, err := tr.Request(ctx, -1, 10); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative off: got %v, want ErrFormat", err)
	}
	if _, err := tr.Request(ctx, 0, -1); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative len: got %v, want ErrFormat", err)
	}
	if _, err := tr.Request(ctx, int64(len(data)), 1); !errors.Is(err, ErrFormat) {
		t.Fatalf("past EOF: got %v, want ErrFormat", err)
	}
	if _, err := tr.Request(ctx, int64(len(data))-5, 6); !errors.Is(err, ErrFormat) {
		t.Fatalf("crossing EOF: got %v, want ErrFormat", err)
	}
	if _, err := tr.Request(ctx, 0, DefaultMaxCoalesce+1); !errors.Is(err, ErrLimit) {
		t.Fatalf("over DefaultMaxCoalesce: got %v, want ErrLimit", err)
	}

	// End-to-end reads through rangefeed.Source with coalescing and EOF clamping.
	job, tr2, err := openHTTP(ctx, targetURL, Options{
		BlockSize:   4096,
		MaxCoalesce: 16384,
		CacheBytes:  32768,
	}, true)
	if err != nil {
		t.Fatalf("openHTTP: %v", err)
	}
	defer tr2.Close()

	buf := make([]byte, 10000)
	n, err := job.Source.ReadAt(buf, 1234)
	if err != nil || n != len(buf) || !bytes.Equal(buf, data[1234:11234]) {
		t.Fatalf("Source.ReadAt mid: got (%d, %v)", n, err)
	}
	tail := make([]byte, 1000)
	n, err = job.Source.ReadAt(tail, int64(len(data))-250)
	if n != 250 || !errors.Is(err, io.EOF) || !bytes.Equal(tail[:250], data[len(data)-250:]) {
		t.Fatalf("Source.ReadAt tail: got (%d, %v)", n, err)
	}
}

func TestHTTPTransportHeadProbing(t *testing.T) {
	data := makeTestBytes(8192)
	wantPath := "/" + testHTTPToken + "/p21-system.img"

	t.Run("HEAD 206 carries total length", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != wantPath {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(data)))
				w.Header().Set("Content-Length", "1")
				w.WriteHeader(http.StatusPartialContent)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-99/%d", len(data)))
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[:100])
		}))
		defer srv.Close()

		tr, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true)
		if err != nil {
			t.Fatalf("HEAD 206 probe: %v", err)
		}
		defer tr.Close()
		if tr.Size() != int64(len(data)) {
			t.Fatalf("Size() = %d, want %d", tr.Size(), len(data))
		}
		got, err := tr.Request(context.Background(), 0, 100)
		if err != nil || !bytes.Equal(got, data[:100]) {
			t.Fatalf("Request after HEAD 206: got (%d bytes, %v)", len(got), err)
		}
	})

	t.Run("HEAD 200 Accept-Ranges none refused", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "none")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		if _, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Accept-Ranges none: got %v, want ErrUnsupported", err)
		}
	})

	t.Run("HEAD oversize Content-Length refused", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.FormatInt(MaxFileSize+1, 10))
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		if _, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true); !errors.Is(err, ErrLimit) {
			t.Fatalf("oversize HEAD: got %v, want ErrLimit", err)
		}
	})

	t.Run("HEAD 403 maps to ErrAuth", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		if _, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true); !errors.Is(err, ErrAuth) {
			t.Fatalf("HEAD 403: got %v, want ErrAuth", err)
		}
	})

	t.Run("HEAD 404 maps to ErrNotFound", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		if _, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true); !errors.Is(err, ErrNotFound) {
			t.Fatalf("HEAD 404: got %v, want ErrNotFound", err)
		}
	})
}

func TestHTTPTransportBadRepliesRefused(t *testing.T) {
	data := makeTestBytes(4096)
	wantPath := "/" + testHTTPToken + "/p21-system.img"

	cases := []struct {
		name    string
		handler func(w http.ResponseWriter, r *http.Request)
		wantErr error
	}{
		{
			name: "GET 200 refused (only 206 allowed on GET)",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data)
			},
			wantErr: ErrFormat,
		},
		{
			name: "missing Content-Range",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:100])
			},
			wantErr: ErrFormat,
		},
		{
			name: "wrong Content-Range start",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 1-100/%d", len(data)))
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[1:101])
			},
			wantErr: ErrFormat,
		},
		{
			name: "wrong Content-Range end",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-98/%d", len(data)))
				w.Header().Set("Content-Length", "99")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:99])
			},
			wantErr: ErrFormat,
		},
		{
			name: "wrong Content-Range total",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-99/%d", len(data)+1))
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:100])
			},
			wantErr: ErrFormat,
		},
		{
			name: "short chunked body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-99/%d", len(data)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:60])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			},
			wantErr: ErrFormat,
		},
		{
			name: "oversize chunked body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-99/%d", len(data)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:120])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			},
			wantErr: ErrFormat,
		},
		{
			name: "oversize Content-Length header",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-99/%d", len(data)))
				w.Header().Set("Content-Length", "105")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:105])
			},
			wantErr: ErrFormat,
		},
		{
			name: "GET 403 maps to ErrAuth",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
			},
			wantErr: ErrAuth,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.Header().Set("Accept-Ranges", "bytes")
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
					w.WriteHeader(http.StatusOK)
					return
				}
				tc.handler(w, r)
			}))
			defer srv.Close()

			tr, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true)
			if err != nil {
				t.Fatalf("newHTTPTransport: %v", err)
			}
			defer tr.Close()

			if _, err := tr.Request(context.Background(), 0, 100); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Request: got %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestHTTPTransportRedirectRefused(t *testing.T) {
	wantPath := "/" + testHTTPToken + "/p21-system.img"
	var followed atomic.Bool

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	t.Run("HEAD redirect refused", func(t *testing.T) {
		followed.Store(false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+wantPath, http.StatusFound)
		}))
		defer srv.Close()

		if _, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true); !errors.Is(err, ErrFormat) {
			t.Fatalf("HEAD redirect: got %v, want ErrFormat", err)
		}
		if followed.Load() {
			t.Fatal("HEAD redirect target was contacted")
		}
	})

	t.Run("GET redirect refused", func(t *testing.T) {
		followed.Store(false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Length", "4096")
				w.WriteHeader(http.StatusOK)
				return
			}
			http.Redirect(w, r, target.URL+wantPath, http.StatusMovedPermanently)
		}))
		defer srv.Close()

		tr, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 5*time.Second, true)
		if err != nil {
			t.Fatalf("newHTTPTransport: %v", err)
		}
		defer tr.Close()

		if _, err := tr.Request(context.Background(), 0, 128); !errors.Is(err, ErrFormat) {
			t.Fatalf("GET redirect: got %v, want ErrFormat", err)
		}
		if followed.Load() {
			t.Fatal("GET redirect target was contacted")
		}
	})
}

func TestHTTPTransportRequestTimeout(t *testing.T) {
	wantPath := "/" + testHTTPToken + "/p21-system.img"
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", "4096")
			w.WriteHeader(http.StatusOK)
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	tr, err := newHTTPTransport(context.Background(), srv.URL+wantPath, 60*time.Millisecond, true)
	if err != nil {
		t.Fatalf("newHTTPTransport: %v", err)
	}
	defer tr.Close()

	_, err = tr.Request(context.Background(), 0, 128)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hung GET: got %v, want ErrTimeout wrapping context.DeadlineExceeded", err)
	}
}

func TestHTTPSourceFetchLimit(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(4 * blk))
	srv, _ := newRangeTestServer(t, testHTTPToken, "p21-system.img", data)
	targetURL := srv.URL + "/" + testHTTPToken + "/p21-system.img"

	job, tr, err := openHTTP(context.Background(), targetURL, Options{
		BlockSize:     blk,
		MaxCoalesce:   blk,
		CacheBytes:    blk,
		MaxFetchBytes: 2 * blk,
	}, true)
	if err != nil {
		t.Fatalf("openHTTP: %v", err)
	}
	defer tr.Close()

	buf := make([]byte, 64)
	if _, err := job.Source.ReadAt(buf, 0); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if _, err := job.Source.ReadAt(buf, 2*blk); err != nil {
		t.Fatalf("second read: %v", err)
	}
	if _, err := job.Source.ReadAt(buf, 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("third read exceeding MaxFetchBytes: got %v, want ErrLimit", err)
	}
}
