// Package secure carries Mogu messages over authenticated Noise channels.
// It wraps an already upgraded TCP WebSocket; local Unix sockets do not use it.
package secure

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/coder/websocket"
	"github.com/flynn/noise"
)

const (
	// Each binary WebSocket message contains one Noise record. The encrypted
	// first byte says whether another record belongs to this message.
	overhead = 1 + 16
	maxPart  = noise.MaxMsgLen - overhead
)

var errChannel = errors.New("secure channel failed")

// Conn supports one reader and one writer concurrently. Its two cipher
// states maintain independent nonce sequences for the entire connection.
// Any failed read or write is terminal: never retry with the same keys.
type Conn struct {
	ws         *websocket.Conn
	send, recv *noise.CipherState
	limit      int64
	writeBuf   []byte
	readBuf    []byte
}

// CloseNow interrupts both directions without a close handshake.
func (c *Conn) CloseNow() error {
	if err := c.ws.CloseNow(); err != nil {
		return errChannel
	}
	return nil
}

// Never propagate peer-controlled WebSocket errors (including close reasons).
func fail(ctx context.Context, ws *websocket.Conn) error {
	_ = ws.CloseNow()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errChannel
}

// Read authenticates a whole logical text message before making any bytes
// available. JSON and application-level validation belong to the caller.
func (c *Conn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	data, err := c.read(ctx, c.limit)
	if err != nil {
		return 0, nil, err
	}
	return websocket.MessageText, data, nil
}

func (c *Conn) readRecord(ctx context.Context, limit int) ([]byte, error) {
	c.ws.SetReadLimit(int64(limit))
	kind, r, err := c.ws.Reader(ctx)
	if err != nil || kind != websocket.MessageBinary {
		return nil, errChannel
	}
	buf := c.readBuf[:0:min(cap(c.readBuf), limit)]
	for {
		if len(buf) == cap(buf) {
			if cap(buf) >= limit {
				var extra [1]byte
				n, err := r.Read(extra[:])
				if err == io.EOF && n == 0 {
					return buf, nil
				}
				return nil, errChannel
			}
			next := min(max(512, cap(buf)*2), limit)
			grown := make([]byte, len(buf), next)
			copy(grown, buf)
			c.readBuf = grown
			buf = grown
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return nil, errChannel
		}
	}
}

func (c *Conn) read(ctx context.Context, remaining int64) ([]byte, error) {
	var out []byte
	for {
		// Apply the smaller credential/ack and tail limits before allocation.
		maxRecord := int(min(remaining, maxPart) + overhead)
		record, err := c.readRecord(ctx, maxRecord)
		if err != nil || len(record) <= overhead {
			return nil, fail(ctx, c.ws)
		}
		part, err := c.recv.Decrypt(record[:0], nil, record)
		if err != nil {
			return nil, fail(ctx, c.ws)
		}
		flag, data := part[0], part[1:]
		remaining -= int64(len(data))
		if remaining < 0 || flag > 1 || flag == 1 && (len(data) != maxPart || remaining == 0) {
			return nil, fail(ctx, c.ws)
		}
		if out == nil && flag == 0 {
			return bytes.Clone(data), nil
		}
		if out == nil {
			out = make([]byte, 0, min(int64(2*maxPart), int64(len(data))+remaining))
		}
		out = append(out, data...)
		if flag == 0 {
			return out, nil
		}
	}
}

// Write encrypts a nonempty logical text message without modifying data,
// which may be shared between subscribers.
func (c *Conn) Write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	if kind != websocket.MessageText || len(data) == 0 {
		return fail(ctx, c.ws)
	}
	need := min(maxPart, len(data)) + overhead
	if cap(c.writeBuf) < need {
		c.writeBuf = make([]byte, need)
	}
	buf := c.writeBuf[:need]
	for len(data) > 0 {
		n := min(maxPart, len(data))
		buf[0] = 0
		if n < len(data) {
			buf[0] = 1
		}
		copy(buf[1:], data[:n])
		record, err := c.send.Encrypt(buf[:0], nil, buf[:n+1])
		if err != nil || c.ws.Write(ctx, websocket.MessageBinary, record) != nil {
			return fail(ctx, c.ws)
		}
		data = data[n:]
	}
	return nil
}
