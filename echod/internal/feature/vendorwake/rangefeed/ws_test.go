package rangefeed

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestCheckOrigin(t *testing.T) {
	makeReq := func(host string, useTLS bool, origins ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/vendor-wake/upload", nil)
		r.Host = host
		if useTLS {
			r.TLS = &tls.ConnectionState{}
		}
		for _, o := range origins {
			r.Header.Add("Origin", o)
		}
		return r
	}

	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"nil request", nil, false},
		{"exact http match", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:8080"), true},
		{"case insensitive host", makeReq("Echo.Local:8080", false, "http://echo.local:8080"), true},
		{"http default port on host", makeReq("198.51.100.10:80", false, "http://198.51.100.10"), true},
		{"http default port on origin", makeReq("198.51.100.10", false, "http://198.51.100.10:80"), true},
		{"https exact match", makeReq("198.51.100.10:8443", true, "https://198.51.100.10:8443"), true},
		{"https default port", makeReq("198.51.100.10:443", true, "https://198.51.100.10"), true},
		{"ipv6 with port", makeReq("[::1]:8080", false, "http://[::1]:8080"), true},
		{"ipv6 default port", makeReq("[::1]:80", false, "http://[::1]"), true},
		{"missing origin", makeReq("198.51.100.10:8080", false), false},
		{"empty origin", makeReq("198.51.100.10:8080", false, ""), false},
		{"null origin", makeReq("198.51.100.10:8080", false, "null"), false},
		{"multiple origins", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:8080", "http://198.51.100.10:8080"), false},
		{"wrong host", makeReq("198.51.100.10:8080", false, "http://198.51.100.99:8080"), false},
		{"wrong port", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:9090"), false},
		{"http origin against tls", makeReq("198.51.100.10:443", true, "http://198.51.100.10:443"), false},
		{"https origin against plain http", makeReq("198.51.100.10:80", false, "https://198.51.100.10:80"), false},
		{"origin with path", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:8080/page"), false},
		{"origin with query", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:8080?x=1"), false},
		{"origin with fragment", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:8080#a"), false},
		{"origin with userinfo", makeReq("198.51.100.10:8080", false, "http://user@198.51.100.10:8080"), false},
		{"invalid port", makeReq("198.51.100.10:8080", false, "http://198.51.100.10:99999"), false},
		{"ws scheme rejected", makeReq("198.51.100.10:8080", false, "ws://198.51.100.10:8080"), false},
	}

	for _, tc := range cases {
		if got := CheckOrigin(tc.req); got != tc.want {
			t.Errorf("%s: CheckOrigin() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type serverMsg struct {
	Op      string   `json:"op"`
	ID      uint64   `json:"id"`
	Off     int64    `json:"off"`
	Len     int64    `json:"len"`
	Stage   string   `json:"stage"`
	Message string   `json:"message"`
	Read    int64    `json:"read"`
	Total   int64    `json:"total"`
	Pass    int      `json:"pass"`
	Passes  int      `json:"passes"`
	Device  string   `json:"device"`
	Build   string   `json:"build"`
	Locales []string `json:"locales"`
	Code    string   `json:"code"`
}

func startTestWSServer(t *testing.T, opts ServeOptions, fn JobFunc) (wsURL, origin string, srvErr <-chan error) {
	t.Helper()
	up := NewUpgrader()
	errCh := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		errCh <- ServeConn(r.Context(), conn, opts, fn)
	}))
	t.Cleanup(srv.Close)

	origin = srv.URL
	wsURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	return wsURL, origin, errCh
}

func dialWS(wsURL, origin string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	return websocket.DefaultDialer.Dial(wsURL, hdr)
}

func binaryReply(id uint64, payload []byte) []byte {
	frame := make([]byte, FrameHeaderSize+len(payload))
	binary.BigEndian.PutUint64(frame[:FrameHeaderSize], id)
	copy(frame[FrameHeaderSize:], payload)
	return frame
}

func waitErr(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ServeConn to return")
		return nil
	}
}

func TestWSRoundTrip(t *testing.T) {
	const (
		token = "test-session-token-0123456789abcdef"
		blk   = int64(4096)
	)
	data := makeTestBytes(int(10*blk + 511))

	wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
		ExpectedToken: token,
		Source: Options{
			BlockSize:   blk,
			MaxCoalesce: 4 * blk,
			CacheBytes:  16 * blk,
		},
	}, func(ctx context.Context, job *Job) (Done, error) {
		if job.Name != "backup.img" {
			return Done{}, errors.New("unexpected job name: " + job.Name)
		}
		if job.Size != int64(len(data)) || job.Source.Size() != int64(len(data)) {
			return Done{}, errors.New("unexpected job size")
		}
		if err := job.Progress(Progress{
			Stage:   "inspect",
			Message: "reading image",
			Read:    0,
			Total:   job.Size,
			Pass:    1,
			Passes:  1,
		}); err != nil {
			return Done{}, err
		}

		// Probe tail first (random access), then read whole file sequentially.
		tail := make([]byte, 256)
		tailOff := int64(len(data)) - 256
		if n, err := job.Source.ReadAt(tail, tailOff); err != nil || n != len(tail) {
			return Done{}, errors.New("tail read failed")
		}
		if !bytes.Equal(tail, data[tailOff:]) {
			return Done{}, errors.New("tail data mismatch")
		}

		whole := make([]byte, len(data))
		for off := int64(0); off < int64(len(data)); {
			step := int64(3000) // intentionally unaligned
			if off+step > int64(len(data)) {
				step = int64(len(data)) - off
			}
			n, err := job.Source.ReadAt(whole[off:off+step], off)
			if err != nil || int64(n) != step {
				return Done{}, errors.New("sequential read failed")
			}
			off += step
		}
		if !bytes.Equal(whole, data) {
			return Done{}, errors.New("full file mismatch")
		}

		if err := job.Progress(Progress{
			Stage:  "stage",
			Read:   job.Source.Fetched(),
			Total:  job.Size,
			Pass:   1,
			Passes: 1,
		}); err != nil {
			return Done{}, err
		}

		return Done{
			Device:  "athena",
			Build:   "7569",
			Locales: []string{"en-US", "de-DE"},
			Message: "ready",
		}, nil
	})

	conn, _, err := dialWS(wsURL, origin)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(Hello{
		Op:    "hello",
		Token: token,
		Size:  int64(len(data)),
		Name:  "backup.img",
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	var (
		reads      int
		progresses []serverMsg
		doneMsg    serverMsg
		gotDone    bool
	)
	for !gotDone {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		mt, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("client read: %v", err)
		}
		if mt != websocket.TextMessage {
			t.Fatalf("unexpected server frame type %d", mt)
		}
		var msg serverMsg
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal server msg: %v", err)
		}
		switch msg.Op {
		case "read":
			reads++
			end := msg.Off + msg.Len
			if end > int64(len(data)) {
				end = int64(len(data))
			}
			reply := binaryReply(msg.ID, data[msg.Off:end])
			if err := conn.WriteMessage(websocket.BinaryMessage, reply); err != nil {
				t.Fatalf("write binary reply: %v", err)
			}
		case "progress":
			progresses = append(progresses, msg)
		case "done":
			doneMsg = msg
			gotDone = true
		case "error":
			t.Fatalf("unexpected error frame: %+v", msg)
		default:
			t.Fatalf("unexpected server op %q", msg.Op)
		}
	}

	if err := waitErr(t, srvErr); err != nil {
		t.Fatalf("ServeConn returned error: %v", err)
	}
	if reads == 0 {
		t.Fatal("expected at least one range read")
	}
	if len(progresses) != 2 || progresses[0].Stage != "inspect" || progresses[1].Stage != "stage" {
		t.Fatalf("unexpected progress frames: %+v", progresses)
	}
	if doneMsg.Device != "athena" || doneMsg.Build != "7569" || len(doneMsg.Locales) != 2 || doneMsg.Message != "ready" {
		t.Fatalf("unexpected done frame: %+v", doneMsg)
	}
}

func TestWSOriginAndAuthFailures(t *testing.T) {
	const token = "valid-session-token"

	t.Run("missing_origin", func(t *testing.T) {
		wsURL, _, _ := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			t.Error("job should not run")
			return Done{}, nil
		})
		conn, resp, err := dialWS(wsURL, "")
		if err == nil {
			conn.Close()
			t.Fatal("expected upgrade failure without Origin")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %v, want 403 Forbidden", resp)
		}
	})

	t.Run("wrong_origin", func(t *testing.T) {
		wsURL, _, _ := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			t.Error("job should not run")
			return Done{}, nil
		})
		conn, resp, err := dialWS(wsURL, "http://198.51.100.99:8080")
		if err == nil {
			conn.Close()
			t.Fatal("expected upgrade failure with wrong Origin")
		}
		if resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %v, want 403 Forbidden", resp)
		}
	})

	t.Run("wrong_token", func(t *testing.T) {
		called := false
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			called = true
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()

		_ = conn.WriteJSON(Hello{Token: "wrong-token", Size: 4096, Name: "a.img"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read error frame: %v", err)
		}
		var msg serverMsg
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if msg.Op != "error" || msg.Code != "auth" {
			t.Fatalf("got frame %+v, want error/auth", msg)
		}
		if err := waitErr(t, srvErr); !errors.Is(err, ErrAuth) {
			t.Fatalf("ServeConn err = %v, want ErrAuth", err)
		}
		if called {
			t.Fatal("job handler ran despite invalid token")
		}
	})

	t.Run("empty_expected_token", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: ""}, func(ctx context.Context, job *Job) (Done, error) {
			t.Error("job should not run with empty expected token")
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.WriteJSON(Hello{Token: "", Size: 100})
		if err := waitErr(t, srvErr); !errors.Is(err, ErrAuth) {
			t.Fatalf("ServeConn err = %v, want ErrAuth", err)
		}
	})

	t.Run("binary_first_frame", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte("binary-hello"))
		if err := waitErr(t, srvErr); !errors.Is(err, ErrFormat) {
			t.Fatalf("ServeConn err = %v, want ErrFormat", err)
		}
	})

	t.Run("invalid_hello_json", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte("{bad-json"))
		if err := waitErr(t, srvErr); !errors.Is(err, ErrFormat) {
			t.Fatalf("ServeConn err = %v, want ErrFormat", err)
		}
	})

	t.Run("wrong_hello_op", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		_ = conn.WriteJSON(Hello{Op: "read", Token: token, Size: 100})
		if err := waitErr(t, srvErr); !errors.Is(err, ErrFormat) {
			t.Fatalf("ServeConn err = %v, want ErrFormat", err)
		}
	})
}

func TestWSInvalidHelloValues(t *testing.T) {
	const token = "hello-val-token"

	cases := []struct {
		name    string
		send    func(*websocket.Conn)
		wantErr error
	}{
		{
			name: "negative_size",
			send: func(c *websocket.Conn) {
				_ = c.WriteJSON(Hello{Token: token, Size: -5, Name: "a.img"})
			},
			wantErr: ErrFormat,
		},
		{
			name: "oversize_file",
			send: func(c *websocket.Conn) {
				_ = c.WriteJSON(Hello{Token: token, Size: MaxFileSize + 1, Name: "huge.img"})
			},
			wantErr: ErrLimit,
		},
		{
			name: "oversize_hello_frame",
			send: func(c *websocket.Conn) {
				pad := strings.Repeat("x", int(maxControlFrame)+64)
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"token":"`+token+`","name":"`+pad+`"}`))
			},
			wantErr: ErrLimit,
		},
		{
			name: "control_char_name",
			send: func(c *websocket.Conn) {
				_ = c.WriteJSON(Hello{Token: token, Size: 1024, Name: "bad\nname.img"})
			},
			wantErr: ErrFormat,
		},
		{
			name: "too_long_name",
			send: func(c *websocket.Conn) {
				_ = c.WriteJSON(Hello{Token: token, Size: 1024, Name: strings.Repeat("a", maxFileNameLen+1)})
			},
			wantErr: ErrLimit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{ExpectedToken: token}, func(ctx context.Context, job *Job) (Done, error) {
				t.Error("job should not run")
				return Done{}, nil
			})
			conn, _, err := dialWS(wsURL, origin)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			tc.send(conn)
			if err := waitErr(t, srvErr); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ServeConn err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	t.Run("hello_timeout", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
			ExpectedToken: token,
			HelloTimeout:  50 * time.Millisecond,
		}, func(ctx context.Context, job *Job) (Done, error) {
			t.Error("job should not run")
			return Done{}, nil
		})
		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read timeout error frame: %v", err)
		}
		var msg serverMsg
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if msg.Op != "error" || msg.Code != "timeout" {
			t.Fatalf("got frame %+v, want error/timeout", msg)
		}
		if err := waitErr(t, srvErr); !errors.Is(err, ErrTimeout) {
			t.Fatalf("ServeConn err = %v, want ErrTimeout", err)
		}
	})
}

func TestWSProtocolErrors(t *testing.T) {
	const (
		token = "proto-err-token"
		blk   = int64(4096)
	)

	cases := []struct {
		name      string
		respond   func(c *websocket.Conn, req serverMsg)
		wantErrs  []error
		wantCode  string
		customMsg bool
	}{
		{
			name: "short_binary_header",
			respond: func(c *websocket.Conn, req serverMsg) {
				_ = c.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3, 4})
			},
			wantErrs: []error{ErrFormat},
			wantCode: "format",
		},
		{
			name: "oversize_payload",
			respond: func(c *websocket.Conn, req serverMsg) {
				_ = c.WriteMessage(websocket.BinaryMessage, binaryReply(req.ID, make([]byte, req.Len+1)))
			},
			wantErrs:  []error{ErrFormat},
			wantCode:  "custom_format",
			customMsg: true,
		},
		{
			name: "frame_exceeds_max_ws_frame",
			respond: func(c *websocket.Conn, req serverMsg) {
				big := make([]byte, MaxWSFrame+1)
				binary.BigEndian.PutUint64(big[:FrameHeaderSize], req.ID)
				_ = c.WriteMessage(websocket.BinaryMessage, big)
			},
			wantErrs: []error{ErrFormat, ErrLimit},
		},
		{
			name: "unexpected_id",
			respond: func(c *websocket.Conn, req serverMsg) {
				_ = c.WriteMessage(websocket.BinaryMessage, binaryReply(req.ID+99, make([]byte, req.Len)))
			},
			wantErrs: []error{ErrFormat},
			wantCode: "format",
		},
		{
			name: "short_reply_data",
			respond: func(c *websocket.Conn, req serverMsg) {
				_ = c.WriteMessage(websocket.BinaryMessage, binaryReply(req.ID, make([]byte, req.Len-1)))
			},
			wantErrs: []error{ErrFormat},
			wantCode: "format",
		},
		{
			name: "unexpected_client_text_op",
			respond: func(c *websocket.Conn, req serverMsg) {
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":"bogus"}`))
			},
			wantErrs: []error{ErrFormat},
			wantCode: "format",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := ServeOptions{
				ExpectedToken: token,
				Source: Options{
					BlockSize:      blk,
					MaxCoalesce:    4 * blk,
					RequestTimeout: 2 * time.Second,
				},
			}
			if tc.customMsg {
				opts.FormatError = func(err error) ErrorMsg {
					return ErrorMsg{Code: "custom_format", Message: "bad frame"}
				}
			}

			wsURL, origin, srvErr := startTestWSServer(t, opts, func(ctx context.Context, job *Job) (Done, error) {
				buf := make([]byte, 64)
				_, err := job.Source.ReadAt(buf, 0)
				return Done{}, err
			})

			conn, _, err := dialWS(wsURL, origin)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()

			if err := conn.WriteJSON(Hello{Token: token, Size: 2 * blk, Name: "bad.img"}); err != nil {
				t.Fatalf("write hello: %v", err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, raw, err := conn.ReadMessage()
			if err != nil {
				t.Fatalf("read request: %v", err)
			}
			var req serverMsg
			if err := json.Unmarshal(raw, &req); err != nil || req.Op != "read" {
				t.Fatalf("got %q (%v), want read request", string(raw), err)
			}

			tc.respond(conn, req)

			if tc.wantCode != "" {
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, errRaw, err := conn.ReadMessage()
				if err != nil {
					t.Fatalf("read error frame: %v", err)
				}
				var em serverMsg
				if err := json.Unmarshal(errRaw, &em); err != nil {
					t.Fatalf("unmarshal error frame: %v", err)
				}
				if em.Op != "error" || em.Code != tc.wantCode {
					t.Fatalf("error frame = %+v, want code %q", em, tc.wantCode)
				}
			}

			gotErr := waitErr(t, srvErr)
			for _, want := range tc.wantErrs {
				if !errors.Is(gotErr, want) {
					t.Fatalf("ServeConn err = %v, want %v", gotErr, want)
				}
			}
		})
	}
}

func TestWSHungBrowserTimeout(t *testing.T) {
	const (
		token = "timeout-token"
		blk   = int64(4096)
	)
	wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
		ExpectedToken: token,
		Source: Options{
			BlockSize:      blk,
			RequestTimeout: 50 * time.Millisecond,
		},
	}, func(ctx context.Context, job *Job) (Done, error) {
		_, err := job.Source.ReadAt(make([]byte, 32), 0)
		return Done{}, err
	})

	conn, _, err := dialWS(wsURL, origin)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(Hello{Token: token, Size: 2 * blk, Name: "slow.img"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	var req serverMsg
	if err := json.Unmarshal(raw, &req); err != nil || req.Op != "read" {
		t.Fatalf("unexpected msg %q", string(raw))
	}

	// Intentionally do not answer the read; expect an error frame on timeout.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, errRaw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read timeout error frame: %v", err)
	}
	var em serverMsg
	if err := json.Unmarshal(errRaw, &em); err != nil {
		t.Fatalf("unmarshal error frame: %v", err)
	}
	if em.Op != "error" || em.Code != "timeout" {
		t.Fatalf("error frame = %+v, want error/timeout", em)
	}

	gotErr := waitErr(t, srvErr)
	if !errors.Is(gotErr, ErrTimeout) || !errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("ServeConn err = %v, want ErrTimeout/DeadlineExceeded", gotErr)
	}
}

func TestWSClientCancelAndDisconnect(t *testing.T) {
	const (
		token = "cancel-token"
		blk   = int64(4096)
	)

	t.Run("cancel_frame", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
			ExpectedToken: token,
			Source: Options{
				BlockSize:      blk,
				RequestTimeout: 5 * time.Second,
			},
		}, func(ctx context.Context, job *Job) (Done, error) {
			_, err := job.Source.ReadAt(make([]byte, 32), 0)
			return Done{}, err
		})

		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()

		_ = conn.WriteJSON(Hello{Token: token, Size: 2 * blk, Name: "c.img"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read first request: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"op":"cancel"}`)); err != nil {
			t.Fatalf("write cancel: %v", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, errRaw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read cancel error frame: %v", err)
		}
		var em serverMsg
		if err := json.Unmarshal(errRaw, &em); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if em.Op != "error" || em.Code != "canceled" {
			t.Fatalf("error frame = %+v, want error/canceled", em)
		}
		if gotErr := waitErr(t, srvErr); !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("ServeConn err = %v, want context.Canceled", gotErr)
		}
	})

	t.Run("abrupt_disconnect", func(t *testing.T) {
		wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
			ExpectedToken: token,
			Source: Options{
				BlockSize:      blk,
				RequestTimeout: 5 * time.Second,
			},
		}, func(ctx context.Context, job *Job) (Done, error) {
			_, err := job.Source.ReadAt(make([]byte, 32), 0)
			return Done{}, err
		})

		conn, _, err := dialWS(wsURL, origin)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		_ = conn.WriteJSON(Hello{Token: token, Size: 2 * blk, Name: "d.img"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err := conn.ReadMessage(); err != nil {
			t.Fatalf("read first request: %v", err)
		}
		_ = conn.Close()

		gotErr := waitErr(t, srvErr)
		if !errors.Is(gotErr, ErrClosed) && !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("ServeConn err = %v, want ErrClosed or context.Canceled", gotErr)
		}
	})
}

func TestWSConcurrentOutOfOrderReplies(t *testing.T) {
	const (
		token = "ooo-token"
		blk   = int64(4096)
	)
	data := makeTestBytes(int(8 * blk))

	wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
		ExpectedToken: token,
		Source: Options{
			BlockSize:   blk,
			MaxCoalesce: blk, // 1 block per request so non-adjacent reads stay independent
			CacheBytes:  16 * blk,
		},
	}, func(ctx context.Context, job *Job) (Done, error) {
		targets := []int64{0, 2, 4, 6}
		var wg sync.WaitGroup
		errCh := make(chan error, len(targets))
		for _, b := range targets {
			wg.Add(1)
			go func(blkIdx int64) {
				defer wg.Done()
				buf := make([]byte, blk)
				off := blkIdx * blk
				if n, err := job.Source.ReadAt(buf, off); err != nil || n != int(blk) {
					errCh <- errors.New("ReadAt failed")
					return
				}
				if !bytes.Equal(buf, data[off:off+blk]) {
					errCh <- errors.New("out-of-order block data mismatch")
				}
			}(b)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			return Done{}, err
		}
		return Done{Device: "crown", Message: "ok"}, nil
	})

	conn, _, err := dialWS(wsURL, origin)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(Hello{Token: token, Size: int64(len(data)), Name: "ooo.img"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	// Collect all 4 concurrent read requests before answering any of them.
	reqs := make([]serverMsg, 0, 4)
	for len(reqs) < 4 {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read request %d: %v", len(reqs), err)
		}
		var msg serverMsg
		if err := json.Unmarshal(raw, &msg); err != nil || msg.Op != "read" {
			t.Fatalf("unexpected msg %q (%v)", string(raw), err)
		}
		reqs = append(reqs, msg)
	}

	// Reply in reverse order to exercise ID-based multiplexing.
	for i := len(reqs) - 1; i >= 0; i-- {
		r := reqs[i]
		reply := binaryReply(r.ID, data[r.Off:r.Off+r.Len])
		if err := conn.WriteMessage(websocket.BinaryMessage, reply); err != nil {
			t.Fatalf("write reply %d: %v", i, err)
		}
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, doneRaw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read done: %v", err)
	}
	var done serverMsg
	if err := json.Unmarshal(doneRaw, &done); err != nil || done.Op != "done" || done.Device != "crown" {
		t.Fatalf("unexpected done frame: %q (%v)", string(doneRaw), err)
	}
	if err := waitErr(t, srvErr); err != nil {
		t.Fatalf("ServeConn err: %v", err)
	}
}

func TestValidateFileNameRejectsControlsBidiAndInvalidUTF8(t *testing.T) {
	for _, valid := range []string{"", "update-biscuit.bin", "fireos_é_561179520.tar.gz"} {
		if err := validateFileName(valid); err != nil {
			t.Fatalf("validateFileName(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"bad\x00name.bin",
		"bad\x1bname.bin",
		"bad\x7fname.bin",
		"bad\u009bname.bin",
		"bad\u202ename.bin",
		"bad\u200ename.bin",
		"bad\xffname.bin",
	} {
		if err := validateFileName(invalid); !errors.Is(err, ErrFormat) {
			t.Fatalf("validateFileName(%q) = %v, want ErrFormat", invalid, err)
		}
	}
}
