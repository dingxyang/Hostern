package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	creditFlushThreshold = 16 << 10 // replenish flow-control credit every 16 KiB
	writeChunkSize       = 64 << 10
)

// AttachConn is a framed herdr-core terminal stream that implements
// io.ReadWriteCloser and Resize(cols, rows int) error for internal/terminal.
// Closing AttachConn detaches cleanly without killing the remote terminal.
type AttachConn struct {
	raw     io.ReadWriteCloser
	channel uint32
	info    TerminalInfo

	writeMu sync.Mutex
	pipeR   *io.PipeReader
	pipeW   *io.PipeWriter

	creditMu     sync.Mutex
	pendingBytes uint32
	creditCh     chan struct{}
	doneCh       chan struct{}

	closeOnce sync.Once
	closed    bool
}

// Address returns the herdr-core address (e.g. "t7") of the attached terminal.
func (a *AttachConn) Address() string { return a.info.Address }

// Info returns the terminal metadata received at attach time.
func (a *AttachConn) Info() TerminalInfo { return a.info }

// Attach opens a framed streaming connection to an existing herdr-core terminal.
func (c *Client) Attach(ctx context.Context, opts AttachOptions) (*AttachConn, error) {
	if opts.Cols < 1 {
		opts.Cols = 80
	}
	if opts.Rows < 1 {
		opts.Rows = 24
	}
	raw, err := c.dial(ctx, true)
	if err != nil {
		return nil, err
	}
	finish := watchHandshake(ctx, raw)
	ac, stream, err := attachHandshake(raw, opts)
	if ctxErr := finish(); ctxErr != nil {
		err = ctxErr
	}
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	go ac.creditLoop()
	go ac.readLoop(stream)
	return ac, nil
}

func attachHandshake(raw io.ReadWriteCloser, opts AttachOptions) (*AttachConn, io.Reader, error) {
	br := bufio.NewReaderSize(raw, 64<<10)

	// 1. Switch connection into framed mode via plain JSON-RPC `hello`.
	helloReq, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "hello",
		Params:  helloParams{Framed: true},
	})
	if err != nil {
		return nil, nil, err
	}
	if _, err := raw.Write(append(helloReq, '\n')); err != nil {
		return nil, nil, fmt.Errorf("herdr hello write: %w", err)
	}
	helloLine, err := br.ReadBytes('\n')
	if err != nil {
		return nil, nil, fmt.Errorf("herdr hello read: %w", err)
	}
	var helloResp rpcResponse
	if err := json.Unmarshal(helloLine, &helloResp); err != nil {
		return nil, nil, fmt.Errorf("herdr hello decode: %w", err)
	}
	if helloResp.Error != nil {
		return nil, nil, helloResp.Error
	}
	var hr helloResult
	if err := json.Unmarshal(helloResp.Result, &hr); err != nil || !hr.Framed {
		return nil, nil, errors.New("herdr-core did not enter framed mode")
	}

	// 2. Send `terminal.attach` on channel 0 in framed mode.
	attachReq, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "terminal.attach",
		Params:  opts,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := writeFrame(raw, 0, frameData, attachReq); err != nil {
		return nil, nil, fmt.Errorf("herdr attach write: %w", err)
	}

	// 3. Read channel 0 response (buffering any early stream frames if any arrive).
	var early bytes.Buffer
	var attachRes AttachResult
	for {
		ch, kind, payload, err := readFrame(br)
		if err != nil {
			return nil, nil, fmt.Errorf("herdr attach read: %w", err)
		}
		if ch != 0 && (kind == frameData || kind == frameClose) {
			if early.Len()+9+len(payload) > maxFramePayload {
				return nil, nil, errors.New("herdr attach: early stream buffer exceeded")
			}
			_ = writeFrame(&early, ch, kind, payload)
		}
		if ch != 0 || kind != frameData {
			continue
		}
		var resp rpcResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			return nil, nil, fmt.Errorf("herdr attach decode: %w", err)
		}
		if resp.Error != nil {
			return nil, nil, resp.Error
		}
		if err := json.Unmarshal(resp.Result, &attachRes); err != nil {
			return nil, nil, fmt.Errorf("herdr attach result: %w", err)
		}
		break
	}

	pr, pw := io.Pipe()
	ac := &AttachConn{
		raw:      raw,
		channel:  attachRes.Channel,
		info:     attachRes.Terminal,
		pipeR:    pr,
		pipeW:    pw,
		creditCh: make(chan struct{}, 1),
		doneCh:   make(chan struct{}),
	}
	return ac, io.MultiReader(bytes.NewReader(early.Bytes()), br), nil
}

func (a *AttachConn) creditLoop() {
	for {
		select {
		case <-a.doneCh:
			return
		case <-a.creditCh:
			a.creditMu.Lock()
			grant := a.pendingBytes
			a.pendingBytes = 0
			a.creditMu.Unlock()
			if grant == 0 {
				continue
			}
			var buf [4]byte
			binary.LittleEndian.PutUint32(buf[:], grant)
			a.writeMu.Lock()
			if !a.closed {
				_ = writeFrame(a.raw, a.channel, frameCredit, buf[:])
			}
			a.writeMu.Unlock()
		}
	}
}

func (a *AttachConn) readLoop(r io.Reader) {
	defer func() {
		_ = a.pipeW.Close()
	}()
	for {
		ch, kind, payload, err := readFrame(r)
		if err != nil {
			_ = a.pipeW.CloseWithError(err)
			return
		}
		if ch != a.channel {
			continue
		}
		switch kind {
		case frameData:
			if len(payload) == 0 {
				continue
			}
			if _, err := a.pipeW.Write(payload); err != nil {
				return
			}
			a.ackCredit(uint32(len(payload)))
		case frameClose:
			return
		}
	}
}

func (a *AttachConn) ackCredit(n uint32) {
	a.creditMu.Lock()
	a.pendingBytes += n
	shouldFlush := a.pendingBytes >= creditFlushThreshold
	a.creditMu.Unlock()
	if shouldFlush {
		select {
		case a.creditCh <- struct{}{}:
		default:
		}
	}
}

// Read reads terminal output bytes from the attached herdr-core stream.
func (a *AttachConn) Read(p []byte) (int, error) {
	return a.pipeR.Read(p)
}

// Write sends user input bytes to the attached herdr-core terminal.
func (a *AttachConn) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > writeChunkSize {
			chunk = chunk[:writeChunkSize]
		}
		a.writeMu.Lock()
		if a.closed {
			a.writeMu.Unlock()
			return total, io.ErrClosedPipe
		}
		err := writeFrame(a.raw, a.channel, frameData, chunk)
		a.writeMu.Unlock()
		if err != nil {
			return total, err
		}
		total += len(chunk)
		p = p[len(chunk):]
	}
	return total, nil
}

// Resize notifies herdr-core of the viewer's terminal grid dimensions.
func (a *AttachConn) Resize(cols, rows int) error {
	if cols < 1 {
		cols = 1
	}
	if cols > 65535 {
		cols = 65535
	}
	if rows < 1 {
		rows = 1
	}
	if rows > 65535 {
		rows = 65535
	}
	var buf [4]byte
	binary.LittleEndian.PutUint16(buf[0:2], uint16(cols))
	binary.LittleEndian.PutUint16(buf[2:4], uint16(rows))

	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if a.closed {
		return io.ErrClosedPipe
	}
	return writeFrame(a.raw, a.channel, frameResize, buf[:])
}

// Close detaches from the herdr-core terminal without killing it.
func (a *AttachConn) Close() error {
	var err error
	a.closeOnce.Do(func() {
		close(a.doneCh)
		a.writeMu.Lock()
		a.closed = true
		_ = writeFrame(a.raw, a.channel, frameClose, nil)
		err = a.raw.Close()
		a.writeMu.Unlock()
		_ = a.pipeR.Close()
		_ = a.pipeW.Close()
	})
	return err
}

func writeFrame(w io.Writer, channel uint32, kind uint8, payload []byte) error {
	var hdr [9]byte
	binary.LittleEndian.PutUint32(hdr[0:4], channel)
	hdr[4] = kind
	binary.LittleEndian.PutUint32(hdr[5:9], uint32(len(payload)))
	if err := writeFull(w, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		return writeFull(w, payload)
	}
	return nil
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func readFrame(r io.Reader) (channel uint32, kind uint8, payload []byte, err error) {
	var hdr [9]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	channel = binary.LittleEndian.Uint32(hdr[0:4])
	kind = hdr[4]
	length := binary.LittleEndian.Uint32(hdr[5:9])
	if length > maxFramePayload {
		return 0, 0, nil, fmt.Errorf("herdr frame too large: %d bytes", length)
	}
	if length == 0 {
		return channel, kind, nil, nil
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(r, payload); err != nil {
		return 0, 0, nil, err
	}
	return channel, kind, payload, nil
}
