package runtime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Allow a 256 MiB session plus framing and RPC metadata. LF is not counted.
const nativeFrameLimit = 272 << 20

const frameFragmentSize = 64 << 10

// A lost frame is neither a command rejection nor a process exit.
var (
	ErrFrameTooLarge = fmt.Errorf("Pi stdout frame exceeds %d MiB", nativeFrameLimit>>20)
	ErrInvalidFrame  = errors.New("invalid Pi stdout frame")
)

// FrameDiagnostic returns only local, safe text for a recoverable loss.
func (e Event) FrameDiagnostic() string {
	switch {
	case errors.Is(e.Err, ErrFrameTooLarge):
		return ErrFrameTooLarge.Error()
	case errors.Is(e.Err, ErrInvalidFrame):
		return ErrInvalidFrame.Error()
	}
	return ""
}

// ReadSlice can refill internally, even for a short line. Remember the
// marker of each raw read, including any following lines in the same fill.
type promptReader struct {
	client *Client
	prompt *string
}

func (r *promptReader) Read(p []byte) (int, error) {
	n, err := r.client.stdout.Read(p)
	if n > 0 {
		r.prompt = r.client.lastPrompt.Load()
	}
	return n, err
}

// ReadSlice keeps the common case small. Own full fragments and join them
// just once, without keeping a high-water buffer for the life of the process.
func (c *Client) readFrames(limit int) error {
	src := &promptReader{client: c}
	r := bufio.NewReaderSize(src, frameFragmentSize)
	var chunks [][]byte
	var size int
	for {
		if size == 0 {
			// Pin the first byte's fill before looking for LF. A buffered
			// tail already belongs to the latest fill, even after backpressure.
			if _, err := r.Peek(1); err == io.EOF {
				return nil
			} else if err != nil {
				return err
			}
			c.readPrompt = src.prompt
		}
		part, err := r.ReadSlice('\n')
		part = bytes.TrimSuffix(part, []byte{'\n'})
		switch {
		case len(part) > limit-size:
			prefix := part
			if len(chunks) > 0 {
				prefix = chunks[0]
			}
			chunks = nil
			c.lostFrame(prefix, ErrFrameTooLarge)
			// Resynchronize without allocating or treating the tail as another
			// message. A genuine read failure is still terminal.
			for err == bufio.ErrBufferFull {
				_, err = r.ReadSlice('\n')
			}
		case err == bufio.ErrBufferFull:
			chunks = append(chunks, bytes.Clone(part))
			size += len(part)
			continue
		case err == nil || err == io.EOF:
			var raw []byte
			if len(chunks) == 0 {
				raw = bytes.Clone(part)
			} else {
				raw = bytes.Join(append(chunks, part), nil)
				chunks = nil
			}
			c.handleFrame(bytes.TrimSuffix(raw, []byte{'\r'}))
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		size = 0
	}
}

func (c *Client) lostFrame(raw []byte, reason error) {
	if id, command := responseHeader(raw[:min(len(raw), frameFragmentSize)]); id != "" {
		if call, ok := c.takePending(id, command); ok {
			call.ch <- reply{err: reason}
			return
		}
	}
	// A burst of garbage must not fill the event queue ahead of an ACK.
	// Coalesce until the next decoded frame, but always check pending calls first.
	if reason == ErrInvalidFrame {
		if c.invalidBurst {
			return
		}
		c.invalidBurst = true
	}
	c.emit(Event{Err: reason})
}

// Pi normally writes the envelope before data. Inspect only complete top-level
// fields up to the broken value, rejecting duplicate or partial identities.
func responseHeader(prefix []byte) (id, command string) {
	d := json.NewDecoder(bytes.NewReader(prefix))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return "", ""
	}
	var typ string
	var skip json.RawMessage
fields:
	for {
		key, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ""
		}
		switch key {
		case json.Delim('}'):
			// Two records on one line do not identify a single lost call.
			if len(bytes.TrimSpace(prefix[d.InputOffset():])) != 0 {
				return "", ""
			}
			break fields
		case "type":
			if typ != "" || d.Decode(&typ) != nil || typ != "response" {
				return "", ""
			}
		case "id":
			if id != "" || d.Decode(&id) != nil || id == "" {
				return "", ""
			}
		case "command":
			if command != "" || d.Decode(&command) != nil || command == "" {
				return "", ""
			}
		default:
			// Unmarshal also recognizes case variants. Don't overlook a
			// conflicting identity or accept noncanonical correlation keys.
			name, ok := key.(string)
			if !ok || strings.EqualFold(name, "id") || strings.EqualFold(name, "type") || strings.EqualFold(name, "command") {
				return "", ""
			}
			if d.Decode(&skip) != nil {
				break fields
			}
		}
	}
	if typ != "response" {
		return "", ""
	}
	return id, command
}
