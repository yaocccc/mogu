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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/version"
	"github.com/yaocccc/mogu/web"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, errDoctorIssues) {
			fmt.Fprintln(os.Stderr, "mogud:", err)
		}
		os.Exit(1)
	}
}

// Resolve lazily so --help and --version never require a home directory.
// pluginProxyNote is printed when mogud.json sets pluginHttpProxy.
const pluginProxyNote = "Note: plugin HTTP requests use the proxy at %s (pluginHttpProxy). The proxy, not mogud, resolves and connects " +
	"to each destination, so mogud does not check that the connected address is public.\n"

func stateDir(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	return endpoint.StateDir()
}

func run(ctx context.Context, args []string, out, stderr io.Writer) (runErr error) {
	if len(args) > 0 {
		switch args[0] {
		case "init":
			return runInit(args[1:], os.Stdin, out, stderr)
		case "doctor":
			return runDoctor(args[1:], out, stderr)
		}
	}
	// Interactive init needs the OS signal action while waiting on stdin.
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) > 0 && args[0] == "pair" {
		return runPair(ctx, args[1:], out, stderr)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return errors.New("unexpected -- (use --backend-arg ID=VALUE for backend options)")
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if pairArg(a) {
			return runPairWait(ctx, slices.Concat(args[:i], args[i+1:]), os.Stdin, out, stderr)
		}
		if takesValueFlag(a) {
			i++
		}
	}
	flags := flag.NewFlagSet("mogud", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, `usage: mogud [flags]
       mogud init [flags]     create a backend configuration without overwriting it
       mogud doctor [flags]   check local configuration and backends offline
       mogud pair <command>`)
		flags.PrintDefaults()
	}
	listen := flags.String("listen", proto.DefaultListen, "comma-separated listen addresses: loopback or literal private IPv4 (10/8, 172.16/12, 192.168/16), e.g. 127.0.0.1:8765,192.168.1.5:8765; trust@ before a private address lets anyone reaching that listener use Web without pairing; overrides the entire listen list; default: listen in mogud.json, else "+proto.DefaultListen)
	// Never use a secret as a flag default: usage output prints defaults.
	token := flags.String("token", "", "private token for local clients on the private socket (prefer the MOGU_TOKEN environment variable)")
	backend := backendFlags(flags)
	autoBackends := flags.Bool("auto-backends", true, "discover additional local backends at startup when mogud.json omits backends (includes history scanning)")
	cwd := flags.String("cwd", "", "default project directory")
	idle := flags.Duration("idle-timeout", daemon.DefaultIdleTimeout, "override idleTimeout in mogud.json (0 disables all automatic writer release)")
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	showVersion := flags.Bool("version", false, "show project version")
	flags.Bool("pair", false, "open a pairing window on the running mogud and wait (see mogud --pair --help)")
	noUsage := flags.Bool("no-plan-usage", false, "disable plan usage queries on all backends (account metadata is independent)")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if backend.err != nil {
		flags.Usage()
		return backend.err
	}
	explicit := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if *showVersion {
		fmt.Fprintln(out, "mogud", version.Build())
		return nil
	}
	if *token == "" {
		*token = os.Getenv(proto.EnvToken)
	}
	if flags.NArg() > 0 {
		return errors.New("unexpected positional arguments (use --backend-arg ID=VALUE for backend options)")
	}
	listenSet := explicit["listen"]
	var addrs []listenSpec
	var defaultLoopback bool
	if listenSet {
		var err error
		if addrs, err = parseListen(*listen); err != nil {
			return err
		}
	}
	dir, err := stateDir(*dirFlag)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := prepareStateDir(dir); err != nil {
		return err
	}
	conf, err := daemon.LoadConfig(dir)
	if err != nil {
		return err
	}
	if !explicit["idle-timeout"] {
		*idle = time.Duration(conf.IdleTimeout)
	}
	if !listenSet {
		addrs, defaultLoopback, err = configListen(conf.Listen)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, proto.DaemonConfigFile), err)
		}
	}
	unlock, err := lockState(dir)
	if err != nil {
		return err
	}
	defer unlock()
	ls, err := listenAll(addrs)
	if err != nil {
		return err
	}
	if defaultLoopback {
		// IPv6 loopback is optional. Explicit listen lists remain all-or-nothing.
		if v6, err := listenAll([]listenSpec{{addr: "[::1]:8765"}}); err == nil {
			ls = append(ls, v6...)
		}
	}
	defer closeListeners(ls)
	local, socket, err := listenPrivateSocket(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	tokenPath := filepath.Join(dir, proto.TokenFile)
	generated := *token == ""
	if generated {
		*token, err = loadToken(tokenPath)
		if err != nil {
			return err
		}
	}
	budget := 0 // an explicit maxBytes remains a hard cap
	if conf.Handoff.MaxBytes != nil {
		budget = *conf.Handoff.MaxBytes
	}
	s, err := daemon.New(daemon.Config{
		Token: *token, Cwd: *cwd, StateDir: dir, IdleTimeout: *idle,
		MaxIdleInstances: conf.MaxIdleInstances, MinIdleDuration: time.Duration(conf.MinIdleDuration),
		BackendConfigs: conf.Backends, BackendOverrides: backend.overrides,
		AutoBackends: *autoBackends, Delegates: conf.Delegates,
		HandoffBytes: budget, NoPlanUsage: *noUsage, WebBundle: web.Bundle,
		Plugins: conf.Plugins, PluginHTTPProxy: conf.PluginHTTPProxy,
	})
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, s.Close()) }()
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	defer signal.Stop(reload)
	urls := make([]string, len(ls))
	private, loopback := false, false
	for i, l := range ls {
		urls[i] = l.url
		private = private || !l.loopback
		loopback = loopback || l.loopback
	}
	e := proto.Endpoint{PID: os.Getpid(), URL: primaryURL(ls), URLs: urls, Web: web.UI != nil, Token: *token, Socket: socket, AgentDir: s.FileRoot(), StartedAt: time.Now().UnixMilli()}
	if err = endpoint.Write(dir, e); err != nil {
		return err
	}
	defer endpoint.Remove(dir, e.PID)
	for _, l := range ls {
		fmt.Fprintln(out, "Listening on", l.url)
		if web.UI != nil {
			fmt.Fprintf(out, "Web http://%s/\n", l.Addr())
			if l.trust {
				fmt.Fprintf(out, "Warning: Web on %s requires no pairing. Anyone reaching it, including through port forwards, can run tools as this user.\n", l.Addr())
			}
		}
	}
	fmt.Fprintln(out, "Private socket", socket)
	if private {
		fmt.Fprintln(out, plainPrivateNote)
	}
	if proxy := s.PluginHTTPProxy(); proxy != "" {
		fmt.Fprintf(out, pluginProxyNote, proxy)
	}
	autoConnect := loopback && (conf.LocalWebAutoConnect == nil || *conf.LocalWebAutoConnect)
	if web.UI != nil && autoConnect {
		fmt.Fprintln(out, "Loopback Web access requires no pairing, including other local users and port forwards. Set localWebAutoConnect to false to require pairing.")
	}
	fmt.Fprintln(out, "Devices pair with: mogud --pair")
	if generated {
		fmt.Fprintln(out, "Token file:", tokenPath)
	} else {
		fmt.Fprintln(out, "Token supplied via environment/flag; private discovery record:", filepath.Join(dir, proto.EndpointFile))
	}
	finished := make(chan error, len(ls)+1)
	serve := func(l net.Listener, handler http.Handler) *http.Server {
		httpd := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
		go func() { finished <- httpd.Serve(l) }()
		return httpd
	}
	for _, l := range ls {
		var handler http.Handler = s
		if web.UI != nil {
			// Keep each grant and its policy on the listener that issued it.
			handler = s.WithWeb(web.UI, l.trust || (l.loopback && autoConnect))
		}
		defer serve(l.Listener, handler).Close()
	}
	defer serve(local, s.LocalHandler()).Close()
	for {
		select {
		case err = <-finished:
		case <-ctx.Done():
		case <-s.Done():
		case <-reload:
			if err := s.Reload(); err != nil {
				fmt.Fprintln(stderr, "mogud: reload:", err)
			}
			continue
		}
		break
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func takesValueFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") || strings.Contains(arg, "=") {
		return false
	}
	name := strings.TrimPrefix(arg, "-")
	name = strings.TrimPrefix(name, "-")
	switch name {
	case "listen", "token", "backend-bin", "backend-root", "backend-arg",
		"cwd", "idle-timeout", "state-dir", "url":
		return true
	}
	return false
}

func loadToken(path string) (string, error) {
	st, err := os.Lstat(path)
	if err == nil {
		if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || !ownedByUs(st) || st.Size() > 4096 {
			return "", errors.New("unsafe token file (require private regular file)")
		}
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil {
			return "", err
		}
		if !os.SameFile(st, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 || !ownedByUs(opened) {
			return "", errors.New("unsafe token file (require private regular file)")
		}
		b, err := io.ReadAll(io.LimitReader(f, 4097))
		if err != nil {
			return "", err
		}
		if len(b) > 4096 {
			return "", errors.New("unsafe token file (require private regular file)")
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
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".token-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	token := rand.Text()
	err = tmp.Chmod(0600)
	if err == nil {
		_, err = fmt.Fprintln(tmp, token)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if err = os.Link(tmpName, path); err != nil {
		return "", err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return token, nil
}
