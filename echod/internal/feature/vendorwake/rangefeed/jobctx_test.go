package rangefeed

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A job still reading the file when its time is up goes on (#866: an Echo Show 8's 1.2 GB update file
// takes about 2.5 GB of reads over Wi-Fi, past 20 minutes), and ends as a timeout once it stops reading
// or at its hard end.
func TestJobContextStretchesWhileReading(t *testing.T) {
	var fetched atomic.Int64
	ctx, cancel := newJobContext(context.Background(), 60*time.Millisecond, 400*time.Millisecond, 20*time.Millisecond, fetched.Load)
	defer cancel()
	stop := make(chan struct{})
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				fetched.Add(1)
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	if err := ctx.Err(); err != nil {
		close(stop)
		t.Fatalf("job ended at %v while still reading: %v", 200*time.Millisecond, err)
	}
	close(stop)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("job did not end once it stopped reading")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err = %v, want DeadlineExceeded", ctx.Err())
	}
}

func TestJobContextHardEnd(t *testing.T) {
	var fetched atomic.Int64
	ctx, cancel := newJobContext(context.Background(), 20*time.Millisecond, 120*time.Millisecond, 10*time.Millisecond, func() int64 {
		return fetched.Add(1) // always reading
	})
	defer cancel()
	start := time.Now()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("job did not end at its hard end")
	}
	if took := time.Since(start); took < 100*time.Millisecond {
		t.Fatalf("job ended after %v, before its hard end", took)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err = %v, want DeadlineExceeded", ctx.Err())
	}
	if d, ok := ctx.Deadline(); !ok || d.Sub(start) > 200*time.Millisecond {
		t.Fatalf("Deadline = %v, %v; want the hard end", d, ok)
	}
}

// A job that reads nothing ends at its base time, as before; cancel and the parent end it as canceled.
func TestJobContextIdleAndCancel(t *testing.T) {
	ctx, cancel := newJobContext(context.Background(), 40*time.Millisecond, time.Second, 10*time.Millisecond, func() int64 { return 7 })
	defer cancel()
	start := time.Now()
	<-ctx.Done()
	if took := time.Since(start); took < 40*time.Millisecond || took > 500*time.Millisecond {
		t.Fatalf("idle job ended after %v, want about its base time", took)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err = %v, want DeadlineExceeded", ctx.Err())
	}

	ctx2, cancel2 := newJobContext(context.Background(), time.Second, 2*time.Second, 10*time.Millisecond, func() int64 { return 0 })
	cancel2()
	<-ctx2.Done()
	if !errors.Is(ctx2.Err(), context.Canceled) {
		t.Fatalf("Err after cancel = %v, want Canceled", ctx2.Err())
	}

	parent, parentCancel := context.WithCancel(context.Background())
	ctx3, cancel3 := newJobContext(parent, time.Second, 2*time.Second, 10*time.Millisecond, func() int64 { return 0 })
	defer cancel3()
	parentCancel()
	select {
	case <-ctx3.Done():
	case <-time.After(time.Second):
		t.Fatal("job did not end with its parent")
	}
	if !errors.Is(ctx3.Err(), context.Canceled) {
		t.Fatalf("Err after parent cancel = %v, want Canceled", ctx3.Err())
	}
}

// Without a longer hard end the job keeps its fixed time, as before.
func TestJobContextNoStretch(t *testing.T) {
	var fetched atomic.Int64
	ctx, cancel := newJobContext(context.Background(), 40*time.Millisecond, 0, 10*time.Millisecond, func() int64 { return fetched.Add(1) })
	defer cancel()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("job ran past its fixed time")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err = %v, want DeadlineExceeded", ctx.Err())
	}
}

// ServeConn lets a job that keeps reading run past its JobTimeout and answers done (#866).
func TestWSJobStretchesWhileReading(t *testing.T) {
	const (
		token = "stretch-token"
		blk   = int64(4096)
	)
	data := makeTestBytes(int(64 * blk))
	wsURL, origin, srvErr := startTestWSServer(t, ServeOptions{
		ExpectedToken:     token,
		JobTimeout:        150 * time.Millisecond,
		JobMaxTimeout:     5 * time.Second,
		JobProgressWindow: 60 * time.Millisecond,
		Source:            Options{BlockSize: blk, MaxCoalesce: blk, CacheBytes: 4 * blk},
	}, func(ctx context.Context, job *Job) (Done, error) {
		buf := make([]byte, blk)
		for i := int64(0); i < 25; i++ {
			if _, err := job.Source.ReadAt(buf, i*blk); err != nil {
				return Done{}, err
			}
			select {
			case <-ctx.Done():
				return Done{}, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		return Done{Message: "ready"}, nil
	})
	conn, _, err := dialWS(wsURL, origin)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(Hello{Token: token, Size: int64(len(data)), Name: "update.bin"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("client read: %v", err)
		}
		var msg serverMsg
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		switch msg.Op {
		case "read":
			end := min(msg.Off+msg.Len, int64(len(data)))
			if err := conn.WriteMessage(websocket.BinaryMessage, binaryReply(msg.ID, data[msg.Off:end])); err != nil {
				t.Fatalf("write reply: %v", err)
			}
			continue
		case "done":
		default:
			t.Fatalf("job ended with %+v, want done", msg)
		}
		break
	}
	if err := waitErr(t, srvErr); err != nil {
		t.Fatalf("ServeConn: %v", err)
	}
}

// The job's clock asks how much has been read from its first moment, before the hello has made a
// Source: that asks a nil Source, which has read nothing ([review] on #866).
func TestJobProgressBeforeTheSource(t *testing.T) {
	var source atomic.Pointer[Source]
	if got := source.Load().Fetched(); got != 0 {
		t.Fatalf("no source yet: fetched %d", got)
	}
	ctx, cancel := newJobContext(context.Background(), 20*time.Millisecond, time.Second, 5*time.Millisecond, func() int64 {
		return source.Load().Fetched()
	})
	defer cancel()
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("ended as %v, want a timeout", ctx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a job with no source never timed out")
	}
}
