// Package ptyscreen shares the emulator plumbing of the PTY test tools.
package ptyscreen

import (
	"io"
	"strings"
	"sync"

	"charm.land/cvt"
)

// Attach starts forwarding terminal output and emulator replies. The caller
// owns the PTY and holds mu whenever reading or modifying emulator state.
func Attach(tty io.ReadWriter, em *cvt.Emulator, mu *sync.Mutex) {
	go io.Copy(tty, em)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				mu.Lock()
				_, _ = em.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
}

// Text projects cells into plain-text rows, with one newline per row. The
// caller must hold the emulator lock for the entire snapshot.
func Text(em *cvt.Emulator, w, h int) string {
	var frame strings.Builder
	for y := 0; y < h; y++ {
		var row strings.Builder
		for x := 0; x < w; {
			c := em.CellAt(x, y)
			if c == nil || c.Width <= 0 {
				row.WriteByte(' ')
				x++
				continue
			}
			row.WriteString(c.Content)
			x += c.Width
		}
		frame.WriteString(strings.TrimRight(row.String(), " "))
		frame.WriteByte('\n')
	}
	return frame.String()
}
