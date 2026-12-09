// mogud runs in the foreground until SIGINT/SIGTERM or daemon.shutdown.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mogud:", err)
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", proto.DefaultListen, "listen address (default is loopback)")
	// Never use a secret as a flag default: usage output prints defaults.
	token := flags.String("token", "", "bearer token (prefer the MOGU_TOKEN environment variable)")
	pi := flags.String("pi", os.Getenv("PI_BIN"), "Pi executable")
	agent := flags.String("agent-dir", os.Getenv("PI_CODING_AGENT_DIR"), "Pi agent directory")
	cwd := flags.String("cwd", "", "default project directory")
	idle := flags.Duration("idle-timeout", 10*time.Minute, "release idle writers without subscribers (0 disables)")
	dir := flags.String("state-dir", "", "private mogu daemon state directory")
	version := flags.Bool("version", false, "show version")
	noUsage := flags.Bool("no-plan-usage", false, "do not read OAuth logins or query Codex/Claude plan usage")
	own, pass := args, []string(nil)
	for i, a := range args {
		if a == "--" {
			own, pass = args[:i], args[i+1:]
			break
		}
	}
	if err := flags.Parse(own); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *version {
		fmt.Fprintln(out, "mogud", daemon.Version)
		return nil
	}
	if *token == "" {
		*token = os.Getenv(proto.EnvToken)
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected positional arguments (use -- for Pi options)")
	}
	pass, err := PiArgs(pass, "Pi")
	if err != nil {
		return err
	}
	if *dir == "" {
		*dir, err = endpoint.StateDir()
		if err != nil {
			return err
		}
	}
	*dir, err = filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(*dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("state directory must be private (0700), not a symlink")
	}
	unlock, err := lockState(*dir)
	if err != nil {
		return err
	}
	defer unlock()
	tokenPath := filepath.Join(*dir, proto.TokenFile)
	generated := *token == ""
	if generated {
		*token, err = loadToken(tokenPath)
		if err != nil {
			return err
		}
	}
	*agent, err = rpc.SessionAgentDir(*agent)
	if err != nil {
		return err
	}
	s, err := daemon.New(daemon.Config{Token: *token, AgentDir: *agent, Cwd: *cwd, Pi: *pi, PiArgs: pass, IdleTimeout: *idle, NoPlanUsage: *noUsage, StateDir: *dir})
	if err != nil {
		return err
	}
	defer s.Close()
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer l.Close()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if ip.To4() == nil {
			host = "::1"
		} else {
			host = "127.0.0.1"
		}
	}
	url := "ws://" + net.JoinHostPort(host, port) + proto.WSPath
	e := proto.Endpoint{PID: os.Getpid(), URL: url, Token: *token, AgentDir: *agent, StartedAt: time.Now().UnixMilli()}
	if err = endpoint.Write(*dir, e); err != nil {
		return err
	}
	defer endpoint.Remove(*dir, e.PID)
	fmt.Fprintf(out, "Listening on %s (local URL %s)\n", l.Addr(), url)
	if generated {
		fmt.Fprintln(out, "Token file:", tokenPath)
	} else {
		fmt.Fprintln(out, "Token supplied via environment/flag; private discovery record:", filepath.Join(*dir, proto.EndpointFile))
	}
	httpd := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	finished := make(chan error, 1)
	go func() { finished <- httpd.Serve(l) }()
	select {
	case err = <-finished:
	case <-ctx.Done():
	case <-s.Done():
	}
	_ = httpd.Close()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return errors.Join(err, s.Close())
}
func loadToken(path string) (string, error) {
	st, err := os.Lstat(path)
	if err == nil {
		if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 4096 {
			return "", errors.New("unsafe token file (require private regular file)")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", errors.New("empty token file")
		}
		return v, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	token := rand.Text()
	_, writeErr := fmt.Fprintln(f, token)
	return token, errors.Join(writeErr, f.Close())
}
