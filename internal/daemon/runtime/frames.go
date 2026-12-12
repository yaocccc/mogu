package runtime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Allow a 256 MiB session plus framing and RPC metadata. LF is not counted.
const nativeFrameLimit = 272 << 20

// ErrFrameTooLarge is a lost frame, not a command rejection or a process exit.
var ErrFrameTooLarge = fmt.Errorf("Pi stdout frame exceeds %d MiB", nativeFrameLimit>>20)

// ReadSlice keeps the common case small. Own full fragments and join them
// just once, without keeping a high-water buffer for the life of the process.
func (c *Client) readFrames(limit int) error {
	r := bufio.NewReaderSize(c.stdout, 64<<10)
	var chunks [][]byte
	var size int
	for {
		part, err := r.ReadSlice('\n')
		part = bytes.TrimSuffix(part, []byte{'\n'})
		switch {
		case len(part) > limit-size:
			prefix := part
			if len(chunks) > 0 {
				prefix = chunks[0]
			}
			chunks = nil
			c.oversizedFrame(prefix)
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

func (c *Client) oversizedFrame(prefix []byte) {
	if id := responseID(prefix); id != "" {
		c.mu.Lock()
		call := c.pending[id]
		c.mu.Unlock()
		select {
		case call.ch <- reply{err: ErrFrameTooLarge}:
			return
		default:
		}
	}
	c.emit(Event{Err: ErrFrameTooLarge})
}

// Only inspect the first reader fragment. Pi normally writes the envelope
// before data. Never infer a call from a nested object or a partial string.
func responseID(prefix []byte) string {
	d := json.NewDecoder(bytes.NewReader(prefix))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	var typ, id string
	var skip json.RawMessage
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "type":
			if d.Decode(&typ) != nil || typ != "response" {
				return ""
			}
		case "id":
			if d.Decode(&id) != nil || id == "" {
				return ""
			}
		default:
			if d.Decode(&skip) != nil {
				return ""
			}
		}
		if typ == "response" && id != "" {
			return id
		}
	}
	return ""
}
