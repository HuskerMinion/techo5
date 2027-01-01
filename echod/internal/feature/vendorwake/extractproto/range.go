package extractproto

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// RangeError wraps a range-read failure returned by the parent over fd 3.
type RangeError struct {
	Code uint8
	Msg  string
}

func (e *RangeError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("extractproto: range error code %d", e.Code)
}

func (e *RangeError) Is(target error) bool {
	switch e.Code {
	case rangeErrCanceled:
		return target == context.Canceled
	case rangeErrTimeout:
		return target == context.DeadlineExceeded
	case rangeErrLimit:
		return target == ErrLimit
	default:
		return false
	}
}

type rangeResp struct {
	id      uint64
	status  uint8
	errCode uint8
	errMsg  string
	data    []byte
}

// RangeClient implements io.ReaderAt in the child process by sending bounded
// RangeReq frames to the parent and receiving RangeResp frames on a single
// bidirectional fd. It spawns no background goroutines: concurrent callers use
// a leader-follower reader loop bounded to MaxOutstanding in-flight requests.
type RangeClient struct {
	rw          io.ReadWriter
	fileSize    int64
	maxReqBytes int

	nextID  atomic.Uint64
	sem     chan struct{}
	writeMu sync.Mutex

	mu      sync.Mutex
	cond    *sync.Cond
	reading bool
	pending map[uint64]chan rangeResp
	err     error
}

// NewRangeClient returns a RangeClient backed by rw for a source of fileSize
// bytes using default request size and concurrency limits. A negative fileSize
// disables client-side EOF short-circuiting.
func NewRangeClient(rw io.ReadWriter, fileSize int64) *RangeClient {
	return NewRangeClientWithLimits(rw, fileSize, MaxRangeRequestBytes, MaxOutstanding)
}

// NewRangeClientWithLimits returns a RangeClient backed by rw with per-job
// request size and outstanding-request caps (each clamped to package maximums).
func NewRangeClientWithLimits(rw io.ReadWriter, fileSize int64, maxReqBytes, maxOutstanding int) *RangeClient {
	if maxReqBytes <= 0 || maxReqBytes > MaxRangeRequestBytes {
		maxReqBytes = MaxRangeRequestBytes
	}
	if maxOutstanding <= 0 || maxOutstanding > MaxOutstanding {
		maxOutstanding = MaxOutstanding
	}
	c := &RangeClient{
		rw:          rw,
		fileSize:    fileSize,
		maxReqBytes: maxReqBytes,
		sem:         make(chan struct{}, maxOutstanding),
		pending:     make(map[uint64]chan rangeResp, maxOutstanding),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// ReadAt reads len(p) bytes starting at off by issuing one or more bounded
// range requests (at most maxReqBytes each).
func (c *RangeClient) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative read offset %d", ErrProtocol, off)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if c.fileSize >= 0 && off >= c.fileSize {
		return 0, io.EOF
	}

	total := 0
	for total < len(p) {
		if c.fileSize >= 0 && off+int64(total) >= c.fileSize {
			return total, io.EOF
		}
		rem := len(p) - total
		if rem > c.maxReqBytes {
			rem = c.maxReqBytes
		}
		if c.fileSize >= 0 {
			avail := c.fileSize - (off + int64(total))
			if int64(rem) > avail {
				rem = int(avail)
			}
		}

		resp, err := c.doRequest(off+int64(total), uint32(rem))
		if err != nil {
			return total, err
		}
		if len(resp.data) > rem {
			return total, fmt.Errorf("%w: range response length %d exceeds requested %d", ErrProtocol, len(resp.data), rem)
		}
		n := copy(p[total:], resp.data)
		total += n

		switch resp.status {
		case rangeStatusOK:
			if n == 0 {
				return total, io.ErrUnexpectedEOF
			}
		case rangeStatusEOF:
			if total == len(p) {
				return total, nil
			}
			return total, io.EOF
		case rangeStatusErr:
			return total, &RangeError{Code: resp.errCode, Msg: resp.errMsg}
		default:
			return total, fmt.Errorf("%w: unknown range response status %d", ErrProtocol, resp.status)
		}
	}
	return total, nil
}

func (c *RangeClient) doRequest(off int64, length uint32) (rangeResp, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	id := c.nextID.Add(1)
	if id == 0 {
		id = c.nextID.Add(1)
	}
	waitCh := make(chan rangeResp, 1)

	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return rangeResp{}, err
	}
	c.pending[id] = waitCh
	c.mu.Unlock()

	if err := c.writeReq(id, off, length); err != nil {
		c.failAll(err)
		return rangeResp{}, err
	}

	for {
		select {
		case resp, ok := <-waitCh:
			if !ok {
				return rangeResp{}, c.lastErr()
			}
			return resp, nil
		default:
		}

		c.mu.Lock()
		select {
		case resp, ok := <-waitCh:
			c.mu.Unlock()
			if !ok {
				return rangeResp{}, c.lastErr()
			}
			return resp, nil
		default:
		}
		if c.err != nil {
			err := c.err
			delete(c.pending, id)
			c.mu.Unlock()
			return rangeResp{}, err
		}
		if !c.reading {
			c.reading = true
			c.mu.Unlock()

			resp, err := readRangeRespFrame(c.rw)

			c.mu.Lock()
			c.reading = false
			if err != nil {
				c.failAllLocked(err)
				c.mu.Unlock()
				return rangeResp{}, err
			}
			ch, ok := c.pending[resp.id]
			if !ok {
				err := fmt.Errorf("%w: unexpected range response id %d", ErrProtocol, resp.id)
				c.failAllLocked(err)
				c.mu.Unlock()
				return rangeResp{}, err
			}
			delete(c.pending, resp.id)
			ch <- resp
			c.cond.Broadcast()
			c.mu.Unlock()
			continue
		}
		c.cond.Wait()
		c.mu.Unlock()
	}
}

func (c *RangeClient) writeReq(id uint64, off int64, length uint32) error {
	var buf [frameHeaderSize + rangeReqSize]byte
	buf[0] = frameRangeReq
	binary.BigEndian.PutUint32(buf[1:5], rangeReqSize)
	binary.BigEndian.PutUint64(buf[5:13], id)
	binary.BigEndian.PutUint64(buf[13:21], uint64(off))
	binary.BigEndian.PutUint32(buf[21:25], length)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeFull(c.rw, buf[:])
}

func (c *RangeClient) failAll(err error) {
	c.mu.Lock()
	c.failAllLocked(err)
	c.mu.Unlock()
}

func (c *RangeClient) failAllLocked(err error) {
	if c.err == nil {
		c.err = err
	}
	for pid, ch := range c.pending {
		delete(c.pending, pid)
		close(ch)
	}
	c.cond.Broadcast()
}

func (c *RangeClient) lastErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return io.ErrUnexpectedEOF
}

// ServeRangesOptions configures per-job bounds for ServeRangesWithOptions.
// Zero fields select the package defaults.
type ServeRangesOptions struct {
	MaxRequestBytes     int
	MaxOutstanding      int
	MaxTotalRequests    int
	MaxTotalServedBytes int64
}

type contextReaderAt interface {
	ReadAtContext(ctx context.Context, p []byte, off int64) (int, error)
}

// ServeRanges runs on the parent side, reading RangeReq frames from rw and
// serving bounded reads from src (total size bytes). It enforces
// MaxRangeRequestBytes, MaxOutstanding, DefaultMaxTotalRequests, and
// DefaultMaxTotalServedBytes independently of the child.
// Returning nil means the child closed the range channel cleanly on a frame
// boundary.
func ServeRanges(ctx context.Context, rw io.ReadWriter, src io.ReaderAt, size int64, onRead func(n int64)) error {
	return ServeRangesWithOptions(ctx, rw, src, size, onRead, ServeRangesOptions{})
}

// ServeRangesWithOptions runs ServeRanges with explicit per-job limits.
func ServeRangesWithOptions(ctx context.Context, rw io.ReadWriter, src io.ReaderAt, size int64, onRead func(n int64), opts ServeRangesOptions) error {
	if rw == nil || src == nil {
		return fmt.Errorf("%w: nil range channel or source", ErrProtocol)
	}
	if size < 0 {
		return fmt.Errorf("%w: negative source size %d", ErrProtocol, size)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	maxReqBytes := opts.MaxRequestBytes
	if maxReqBytes <= 0 || maxReqBytes > MaxRangeRequestBytes {
		maxReqBytes = MaxRangeRequestBytes
	}
	maxOut := opts.MaxOutstanding
	if maxOut <= 0 || maxOut > MaxOutstanding {
		maxOut = MaxOutstanding
	}
	maxTotalReqs := opts.MaxTotalRequests
	if maxTotalReqs <= 0 {
		maxTotalReqs = DefaultMaxTotalRequests
	}
	maxTotalServed := opts.MaxTotalServedBytes
	if maxTotalServed <= 0 {
		maxTotalServed = DefaultMaxTotalServedBytes
	}

	srvCtx, srvCancel := context.WithCancel(ctx)
	defer srvCancel()

	if dl, ok := rw.(readDeadliner); ok {
		stopDL := context.AfterFunc(srvCtx, func() {
			_ = dl.SetReadDeadline(time.Now())
			if wdl, ok := rw.(interface{ SetWriteDeadline(time.Time) error }); ok {
				_ = wdl.SetWriteDeadline(time.Now())
			}
		})
		defer stopDL()
		defer func() {
			_ = dl.SetReadDeadline(time.Time{})
			if wdl, ok := rw.(interface{ SetWriteDeadline(time.Time) error }); ok {
				_ = wdl.SetWriteDeadline(time.Time{})
			}
		}()
	}

	bufPool := make(chan []byte, maxOut)
	getBuf := func(n int) []byte {
		select {
		case b := <-bufPool:
			if cap(b) >= n {
				return b[:n]
			}
			return make([]byte, n)
		default:
			return make([]byte, n)
		}
	}
	putBuf := func(b []byte) {
		if b == nil {
			return
		}
		select {
		case bufPool <- b[:cap(b)]:
		default:
		}
	}

	ctxSrc, hasCtxSrc := src.(contextReaderAt)

	var (
		mu          sync.Mutex
		writeMu     sync.Mutex
		active      = make(map[uint64]struct{}, maxOut)
		totalReqs   int
		totalServed int64
		firstErr    error
		wg          sync.WaitGroup
	)
	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
		srvCancel()
	}
	getErr := func() error {
		mu.Lock()
		defer mu.Unlock()
		return firstErr
	}

	for {
		if err := srvCtx.Err(); err != nil {
			if ctx.Err() != nil {
				setErr(ctx.Err())
			}
			break
		}
		if getErr() != nil {
			break
		}

		typ, payloadLen, err := readFrameHeader(rw)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if getErr() != nil {
				break
			}
			if ctx.Err() != nil {
				setErr(ctx.Err())
			} else {
				setErr(err)
			}
			break
		}
		if typ != frameRangeReq {
			setErr(fmt.Errorf("%w: expected range request frame %d, got %d", ErrProtocol, frameRangeReq, typ))
			break
		}
		if payloadLen != rangeReqSize {
			setErr(fmt.Errorf("%w: invalid range request payload size %d", ErrProtocol, payloadLen))
			break
		}
		var reqBuf [rangeReqSize]byte
		if _, err := io.ReadFull(rw, reqBuf[:]); err != nil {
			if getErr() == nil {
				if ctx.Err() != nil {
					setErr(ctx.Err())
				} else {
					setErr(fmt.Errorf("%w: truncated range request: %v", ErrProtocol, err))
				}
			}
			break
		}

		id := binary.BigEndian.Uint64(reqBuf[0:8])
		off := int64(binary.BigEndian.Uint64(reqBuf[8:16]))
		reqLen := binary.BigEndian.Uint32(reqBuf[16:20])

		if id == 0 {
			setErr(fmt.Errorf("%w: zero range request id", ErrProtocol))
			break
		}
		if off < 0 {
			setErr(fmt.Errorf("%w: negative range request offset %d", ErrProtocol, off))
			break
		}
		if reqLen == 0 {
			setErr(fmt.Errorf("%w: zero-length range request", ErrProtocol))
			break
		}
		if uint64(reqLen) > uint64(maxReqBytes) {
			setErr(fmt.Errorf("%w: range request length %d exceeds %d", ErrLimit, reqLen, maxReqBytes))
			break
		}

		var want int64
		if off < size {
			want = int64(reqLen)
			if rem := size - off; want > rem {
				want = rem
			}
		}

		mu.Lock()
		if firstErr != nil {
			mu.Unlock()
			break
		}
		if _, dup := active[id]; dup {
			firstErr = fmt.Errorf("%w: duplicate in-flight range request id %d", ErrProtocol, id)
			mu.Unlock()
			srvCancel()
			break
		}
		if len(active) >= maxOut {
			firstErr = fmt.Errorf("%w: outstanding range requests exceed %d", ErrLimit, maxOut)
			mu.Unlock()
			srvCancel()
			break
		}
		if totalReqs >= maxTotalReqs {
			firstErr = fmt.Errorf("%w: range request count exceeds %d", ErrLimit, maxTotalReqs)
			mu.Unlock()
			srvCancel()
			break
		}
		if want > maxTotalServed-totalServed {
			firstErr = fmt.Errorf("%w: total served range bytes exceed %d", ErrLimit, maxTotalServed)
			mu.Unlock()
			srvCancel()
			break
		}
		totalReqs++
		totalServed += want
		active[id] = struct{}{}
		mu.Unlock()

		wg.Add(1)
		go func(id uint64, off, want int64) {
			defer wg.Done()

			var (
				resp rangeResp
				buf  []byte
			)
			resp.id = id

			if off >= size || want == 0 {
				resp.status = rangeStatusEOF
			} else {
				buf = getBuf(int(want))
				var (
					n       int
					readErr error
				)
				if hasCtxSrc {
					n, readErr = ctxSrc.ReadAtContext(srvCtx, buf, off)
				} else {
					n, readErr = src.ReadAt(buf, off)
				}
				if n > 0 && onRead != nil {
					onRead(int64(n))
				}
				switch {
				case readErr == nil:
					if n == 0 {
						resp.status = rangeStatusErr
						resp.errCode = rangeErrIO
						resp.errMsg = "zero-byte read from source"
						setErr(io.ErrUnexpectedEOF)
					} else {
						resp.status = rangeStatusOK
						resp.data = buf[:n]
					}
				case errors.Is(readErr, io.EOF):
					resp.status = rangeStatusEOF
					resp.data = buf[:n]
				default:
					resp.status = rangeStatusErr
					resp.errCode, resp.errMsg = classifyRangeReadError(readErr)
					setErr(readErr)
				}
			}

			writeMu.Lock()
			mu.Lock()
			delete(active, id)
			mu.Unlock()
			writeErr := writeRangeRespFrame(rw, resp)
			writeMu.Unlock()
			putBuf(buf)
			if writeErr != nil {
				setErr(writeErr)
			}
		}(id, off, want)
	}

	wg.Wait()
	if err := getErr(); err != nil {
		return err
	}
	return ctx.Err()
}

func classifyRangeReadError(err error) (uint8, string) {
	msg := err.Error()
	if len(msg) > MaxErrMsgBytes {
		msg = msg[:MaxErrMsgBytes]
	}
	switch {
	case errors.Is(err, context.Canceled):
		return rangeErrCanceled, msg
	case errors.Is(err, context.DeadlineExceeded):
		return rangeErrTimeout, msg
	case errors.Is(err, ErrLimit):
		return rangeErrLimit, msg
	default:
		return rangeErrIO, msg
	}
}

func writeRangeRespFrame(w io.Writer, resp rangeResp) error {
	if len(resp.data) > MaxRangeRequestBytes {
		return fmt.Errorf("%w: range response data %d exceeds %d", ErrLimit, len(resp.data), MaxRangeRequestBytes)
	}
	msgBytes := []byte(resp.errMsg)
	if len(msgBytes) > MaxErrMsgBytes {
		msgBytes = msgBytes[:MaxErrMsgBytes]
	}
	payloadLen := uint32(rangeRespHeadSize + len(resp.data) + len(msgBytes))
	var hdr [frameHeaderSize + rangeRespHeadSize]byte
	hdr[0] = frameRangeResp
	binary.BigEndian.PutUint32(hdr[1:5], payloadLen)
	binary.BigEndian.PutUint64(hdr[5:13], resp.id)
	hdr[13] = resp.status
	hdr[14] = resp.errCode
	binary.BigEndian.PutUint32(hdr[15:19], uint32(len(resp.data)))

	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	if len(resp.data) > 0 {
		if err := writeFull(w, resp.data); err != nil {
			return err
		}
	}
	if len(msgBytes) > 0 {
		if err := writeFull(w, msgBytes); err != nil {
			return err
		}
	}
	return nil
}

func readRangeRespFrame(r io.Reader) (rangeResp, error) {
	const maxRespPayload = rangeRespHeadSize + MaxRangeRequestBytes + MaxErrMsgBytes
	typ, payloadLen, err := readFrameHeader(r)
	if err != nil {
		return rangeResp{}, err
	}
	if typ != frameRangeResp {
		return rangeResp{}, fmt.Errorf("%w: expected range response frame %d, got %d", ErrProtocol, frameRangeResp, typ)
	}
	if payloadLen < rangeRespHeadSize || payloadLen > maxRespPayload {
		return rangeResp{}, fmt.Errorf("%w: invalid range response length %d", ErrLimit, payloadLen)
	}

	var head [rangeRespHeadSize]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return rangeResp{}, fmt.Errorf("%w: truncated range response header: %v", ErrProtocol, err)
	}
	id := binary.BigEndian.Uint64(head[0:8])
	status := head[8]
	errCode := head[9]
	dataLen := binary.BigEndian.Uint32(head[10:14])
	if dataLen > MaxRangeRequestBytes {
		return rangeResp{}, fmt.Errorf("%w: range response data length %d exceeds %d", ErrLimit, dataLen, MaxRangeRequestBytes)
	}
	rem := payloadLen - rangeRespHeadSize
	if dataLen > rem {
		return rangeResp{}, fmt.Errorf("%w: range response data length %d exceeds frame remainder %d", ErrProtocol, dataLen, rem)
	}
	errMsgLen := rem - dataLen
	if errMsgLen > MaxErrMsgBytes {
		return rangeResp{}, fmt.Errorf("%w: range response error message length %d exceeds %d", ErrLimit, errMsgLen, MaxErrMsgBytes)
	}

	var data []byte
	if dataLen > 0 {
		data = make([]byte, dataLen)
		if _, err := io.ReadFull(r, data); err != nil {
			return rangeResp{}, fmt.Errorf("%w: truncated range response data: %v", ErrProtocol, err)
		}
	}
	var errMsg string
	if errMsgLen > 0 {
		mb := make([]byte, errMsgLen)
		if _, err := io.ReadFull(r, mb); err != nil {
			return rangeResp{}, fmt.Errorf("%w: truncated range response error: %v", ErrProtocol, err)
		}
		errMsg = string(mb)
	}

	return rangeResp{
		id:      id,
		status:  status,
		errCode: errCode,
		errMsg:  errMsg,
		data:    data,
	}, nil
}
