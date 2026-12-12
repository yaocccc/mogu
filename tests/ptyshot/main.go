// ptyshot runs a terminal program in a PTY, feeds it scripted input and prints
// plain-text screenshots. It is a development aid for checking the TUI without
// a human terminal:
//
//	go run ./tests/ptyshot -w 100 -h 30 -- ./bin/mogu \
//	    -- wait:800 shot text:hello key:enter wait:1500 shot
//
// Steps: wait:<ms>  text:<literal>  key:<enter|esc|tab|up|down|left|right|
// pgup|pgdn|home|end|backspace|ctrl+x|alt+enter|alt+up|f2>  raw:<hex>  shot
// shot-on:<text> (capture the first frame containing text, or fail after 8s)
// shotbg (lists every run of cells with a non-default background, as
// "row N cols A-B bg #rrggbb" — "none" means the screen is transparent)
// move:<x>,<y> (pointer motion)  click:<x>,<y>  wheel:<up|down>,<x>,<y>
// press:<x>,<y> drag:<x>,<y> release:<x>,<y> (left button down, motion
// with it held, up: a mouse selection)
// clipboard (prints the last OSC 52 write, decoded and %q-quoted, as
// "clipboard: "..." (N set)"; "clipboard: none" before any)
// sh:<command> (runs "bash -c command" to completion, e.g. to stop a daemon)
// pointer (prints the last OSC 22 pointer shape and how many were set, as
// "pointer: <shape> (N set)"; "none" before any)
package main

import (
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/cvt"
	"github.com/creack/pty"
)

// maxClipboard bounds the recorded OSC 52 payload (base64 bytes).
const maxClipboard = 1 << 20

var keys = map[string]string{
	"enter": "\r", "esc": "\x1b", "tab": "\t", "backspace": "\x7f", "space": " ",
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
	"pgup": "\x1b[5~", "pgdn": "\x1b[6~", "home": "\x1b[H", "end": "\x1b[F",
	"alt+enter": "\x1b\r", "alt+up": "\x1b[1;3A", "ctrl+up": "\x1b[1;5A", "ctrl+down": "\x1b[1;5B",
	"shift+tab": "\x1b[Z", "f2": "\x1bOQ", "delete": "\x1b[3~",
}

func main() {
	w := flag.Int("w", 100, "columns")
	h := flag.Int("h", 30, "rows")
	flag.Parse()
	args := flag.Args()
	split := len(args)
	for i, a := range args {
		if a == "--" {
			split = i
			break
		}
	}
	if split == 0 || split == len(args) {
		fmt.Fprintln(os.Stderr, "usage: ptyshot [-w N] [-h N] -- command args... -- steps...")
		os.Exit(2)
	}
	cmd := exec.Command(args[0], args[1:split]...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(*w), Rows: uint16(*h)})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ptyshot:", err)
		os.Exit(1)
	}
	defer tty.Close()
	var mu sync.Mutex
	e := cvt.NewEmulator(*w, *h)
	// OSC 22 sets the mouse pointer shape; remember it for the pointer step.
	pointerShape, pointerSets := "none", 0
	e.RegisterOscHandler(22, func(data []byte) bool {
		_, shape, _ := strings.Cut(string(data), ";")
		pointerShape, pointerSets = shape, pointerSets+1
		return true
	})
	// OSC 52 writes the clipboard. The emulator reassembles sequences split
	// across reads; only the latest bounded payload is kept.
	clipboard, clipboardSets := "", 0
	e.RegisterOscHandler(52, func(data []byte) bool {
		parts := strings.SplitN(string(data), ";", 3)
		if len(parts) != 3 || parts[2] == "?" {
			return true // a query: nothing was copied
		}
		if len(parts[2]) > maxClipboard {
			clipboard = fmt.Sprintf("<%d base64 bytes, over the %d limit>", len(parts[2]), maxClipboard)
		} else if b, err := base64.StdEncoding.DecodeString(parts[2]); err != nil {
			clipboard = "<invalid base64>"
		} else {
			clipboard = string(b)
		}
		clipboardSets++
		return true
	})
	go io.Copy(tty, e) // terminal query replies
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				mu.Lock()
				_, _ = e.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	shot := 0
	for _, step := range args[split+1:] {
		kind, arg, _ := strings.Cut(step, ":")
		switch kind {
		case "wait":
			ms, _ := strconv.Atoi(arg)
			time.Sleep(time.Duration(ms) * time.Millisecond)
		case "text":
			_, _ = tty.WriteString(arg)
		case "raw":
			b, _ := hex.DecodeString(arg)
			_, _ = tty.Write(b)
		case "key":
			seq, ok := keys[arg]
			if c, found := strings.CutPrefix(arg, "ctrl+"); !ok && found && len(c) == 1 {
				seq, ok = string(rune(c[0]&0x1f)), true
			}
			if !ok {
				fmt.Fprintln(os.Stderr, "ptyshot: unknown key", arg)
				os.Exit(2)
			}
			_, _ = tty.WriteString(seq)
		case "sh":
			// No pipes: a backgrounded daemon must not keep this step waiting.
			c := exec.Command("bash", "-c", arg)
			if err := c.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "ptyshot: sh %q: %v\n", arg, err)
			}
		case "clipboard":
			mu.Lock()
			if clipboardSets == 0 {
				fmt.Println("clipboard: none")
			} else {
				fmt.Printf("clipboard: %q (%d set)\n", clipboard, clipboardSets)
			}
			mu.Unlock()
		case "move", "click", "wheel", "press", "drag", "release":
			_, _ = tty.WriteString(mouseSeq(kind, arg))
		case "shotbg":
			shot++
			mu.Lock()
			fmt.Printf("===== shotbg %d =====\n", shot)
			runs := 0
			for y := 0; y < e.Height(); y++ {
				start, last := -1, ""
				flush := func(x int) {
					if start >= 0 {
						fmt.Printf("row %d cols %d-%d bg %s\n", y, start, x-1, last)
						runs++
					}
					start, last = -1, ""
				}
				for x := 0; x < e.Width(); x++ {
					bg := ""
					if c := e.CellAt(x, y); c != nil && c.Style.Bg != nil {
						r, g, b, _ := c.Style.Bg.RGBA()
						bg = fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
					}
					if bg != last {
						flush(x)
						if bg != "" {
							start, last = x, bg
						}
					}
				}
				flush(e.Width())
			}
			if runs == 0 {
				fmt.Println("none")
			}
			mu.Unlock()
		case "pointer":
			mu.Lock()
			fmt.Printf("pointer: %s (%d set)\n", pointerShape, pointerSets)
			mu.Unlock()
		case "shot", "shot-on":
			deadline := time.Now().Add(8 * time.Second)
			for {
				mu.Lock()
				var frame strings.Builder
				for y := 0; y < e.Height(); y++ {
					var row strings.Builder
					for x := 0; x < e.Width(); {
						c := e.CellAt(x, y)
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
				mu.Unlock()
				if kind == "shot" || strings.Contains(frame.String(), arg) {
					shot++
					fmt.Printf("===== shot %d =====\n%s", shot, frame.String())
					break
				}
				if time.Now().After(deadline) {
					fmt.Fprintf(os.Stderr, "ptyshot: missing %q\n%s", arg, frame.String())
					os.Exit(1)
				}
				time.Sleep(15 * time.Millisecond)
			}
		default:
			fmt.Fprintln(os.Stderr, "ptyshot: unknown step", step)
			os.Exit(2)
		}
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// mouseSeq encodes an SGR mouse event (1-based cells on the wire).
func mouseSeq(kind, arg string) string {
	parts := strings.Split(arg, ",")
	button := "0"
	switch kind {
	case "move":
		button = "35"
	case "drag":
		button = "32" // left button held + motion
	case "wheel":
		button = "64"
		if parts[0] == "down" {
			button = "65"
		}
		parts = parts[1:]
	}
	if len(parts) != 2 {
		fmt.Fprintln(os.Stderr, "ptyshot: bad pointer step", kind, arg)
		os.Exit(2)
	}
	x, _ := strconv.Atoi(parts[0])
	y, _ := strconv.Atoi(parts[1])
	if kind == "release" {
		return fmt.Sprintf("\x1b[<0;%d;%dm", x+1, y+1)
	}
	seq := fmt.Sprintf("\x1b[<%s;%d;%dM", button, x+1, y+1)
	if kind == "click" {
		seq += fmt.Sprintf("\x1b[<0;%d;%dm", x+1, y+1)
	}
	return seq
}
