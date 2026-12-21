// mogud runs in the foreground until SIGINT/SIGTERM or daemon.shutdown.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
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
	for i, a := range args {
		if a == "--" {
			return errors.New("unexpected -- (use --backend-arg ID=VALUE for backend options)")
		}
		if pairArg(a) {
			return runPairWait(ctx, slices.Concat(args[:i], args[i+1:]), os.Stdin, out, stderr)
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
	listen := flags.String("listen", proto.DefaultListen, "comma-separated listen addresses: loopback or literal private IPv4 (10/8, 172.16/12, 192.168/16), e.g. 127.0.0.1:8765,192.168.1.5:8765 (plain ws://: trusted private networks only); default: listen in mogud.json, else "+proto.DefaultListen)
	// Never use a secret as a flag default: usage output prints defaults.
	token := flags.String("token", "", "private token for local clients on the private socket (prefer the MOGU_TOKEN environment variable)")
	backend := backendFlags(flags)
	autoBackends := flags.Bool("auto-backends", true, "discover additional local backends at startup when mogud.json omits backends (includes history scanning)")
	cwd := flags.String("cwd", "", "default project directory")
	idle := flags.Duration("idle-timeout", daemon.DefaultIdleTimeout, "override idleTimeout in mogud.json (0 disables all automatic writer release)")
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	reset := flags.Bool("reset-index", false, "back up and reset an incompatible session index offline (requires confirmation)")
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
	if *reset {
		delete(explicit, "reset-index")
		delete(explicit, "state-dir")
		if flags.NArg() != 0 || len(explicit) != 0 {
			return errors.New("--reset-index accepts only --state-dir")
		}
	}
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
	var addrs []string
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
	if *reset {
		// Restore the default signal action while waiting for confirmation.
		cancel()
		return runResetIndex(dir, os.Stdin, out)
	}
	conf, err := daemon.LoadConfig(dir)
	if err != nil {
		return err
	}
	if !explicit["idle-timeout"] {
		*idle = time.Duration(conf.IdleTimeout)
	}
	if !listenSet {
		source := []string{proto.DefaultListen}
		if len(conf.Listen) > 0 {
			source = conf.Listen
		}
		if addrs, err = parseListen(source...); err != nil {
			if len(conf.Listen) > 0 {
				return fmt.Errorf("%s: %w", filepath.Join(dir, proto.DaemonConfigFile), err)
			}
			return err
		}
	}
	unlock, err := lockState(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := installGuide(dir); err != nil {
		fmt.Fprintln(stderr, "mogud: could not create", GuideFile+":", err)
	}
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
		AutoBackends: *autoBackends, DefaultBackend: conf.DefaultBackend,
		HandoffBytes: budget, NoPlanUsage: *noUsage,
		Plugins: conf.Plugins, PluginHTTPProxy: conf.PluginHTTPProxy,
	})
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, s.Close()) }()
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	defer signal.Stop(reload)
	ls, err := listenAll(addrs)
	if err != nil {
		return err
	}
	defer closeListeners(ls)
	local, socket, err := listenPrivateSocket(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	urls := make([]string, len(ls))
	private := false
	for i, l := range ls {
		urls[i] = l.url
		private = private || !l.loopback
	}
	e := proto.Endpoint{PID: os.Getpid(), URL: primaryURL(ls), URLs: urls, Token: *token, Socket: socket, AgentDir: s.FileRoot(), StartedAt: time.Now().UnixMilli()}
	if err = endpoint.Write(dir, e); err != nil {
		return err
	}
	defer endpoint.Remove(dir, e.PID)
	for _, u := range urls {
		fmt.Fprintln(out, "Listening on", u)
	}
	fmt.Fprintln(out, "Private socket", socket)
	if private {
		fmt.Fprintln(out, plainPrivateNote)
	}
	if proxy := s.PluginHTTPProxy(); proxy != "" {
		fmt.Fprintf(out, pluginProxyNote, proxy)
	}
	fmt.Fprintln(out, "Devices pair with: mogud --pair")
	if generated {
		fmt.Fprintln(out, "Token file:", tokenPath)
	} else {
		fmt.Fprintln(out, "Token supplied via environment/flag; private discovery record:", filepath.Join(dir, proto.EndpointFile))
	}
	httpd := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	localHTTPD := &http.Server{Handler: s.LocalHandler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	finished := make(chan error, len(ls)+1)
	for _, l := range ls {
		go func() { finished <- httpd.Serve(l.Listener) }()
	}
	go func() { finished <- localHTTPD.Serve(local) }()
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
	_ = httpd.Close()
	_ = localHTTPD.Close()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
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
