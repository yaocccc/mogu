// terminal runs only the sandbox-built Mogu client on a real PTY. JSON lines
// on stdin drive keyboard input or read the currently rendered terminal cells.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"charm.land/cvt"
	"github.com/creack/pty"
)

func main() {
	root := os.Getenv("MOGU_E2E")
	if filepath.Dir(root) != "/tmp" || !strings.HasPrefix(filepath.Base(root), "mogu-e2e.") || os.Getenv("HOME") != filepath.Join(root, "home") {
		panic("missing sandbox")
	}
	bin := filepath.Join(root, "mogu")
	if p, err := filepath.EvalSymlinks(bin); err != nil || p != bin {
		panic("invalid sandbox executable")
	}
	cmd := exec.Command(bin, "-c", "--cwd", filepath.Join(root, "proj"))
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	const w, h = 102, 38
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: w, Rows: h})
	if err != nil {
		panic(err)
	}
	// This is the direct, unreaped child launched above from the verified
	// sandbox path; never signal a PID obtained from discovery or another run.
	defer func() { _ = cmd.Process.Kill(); tty.Close(); _ = cmd.Wait() }()
	var mu sync.Mutex
	em := cvt.NewEmulator(w, h)
	go io.Copy(tty, em)
	go func() {
		buf := make([]byte, 32768)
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
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req struct {
			Keys   string
			Screen bool
		}
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil {
			panic(err)
		}
		if req.Keys != "" {
			if _, err := tty.WriteString(req.Keys); err != nil {
				panic(err)
			}
		}
		var s strings.Builder
		if req.Screen {
			mu.Lock()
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
				fmt.Fprintln(&s, strings.TrimRight(row.String(), " "))
			}
			mu.Unlock()
		}
		if err := json.NewEncoder(os.Stdout).Encode(s.String()); err != nil {
			return
		}
	}
}
