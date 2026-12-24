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
		return runPair(ctx, args[1:], os.Stdin, out, stderr)
	}
	for _, a := range args {
		if a == "--" {
			return errors.New("unexpected -- (use --backend-arg ID=VALUE for backend options)")
		}
	}
	flags := flag.NewFlagSet("mogud", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, `usage: mogud [flags]
       mogud pair [flags]     pair another device interactively (QR + PIN)
       mogud pair <command>   manage paired devices (list, revoke, open, status, approve, cancel)
       mogud init [flags]     create a backend configuration without overwriting it
       mogud doctor [flags]   check local configuration and backends offline`)
		flags.PrintDefaults()
	}
	listen := flags.String("listen", proto.DefaultListen, "comma-separated listen addresses: loopback or literal private IPv4 (10/8, 172.16/12, 192.168/16), e.g. 127.0.0.1:8765,192.168.1.5:8765 (plain ws://: trusted private networks only); default: listen in mogud.json, else "+proto.DefaultListen)
	webDirFlag := flags.String("web-dir", "", "optional directory of static WebUI files (e.g. web/dist); disabled when empty (default: webDir in mogud.json)")
	webListenFlag := flags.String("web-listen", "", "optional comma-separated listen addresses for a dedicated WebUI port (loopback or literal private IPv4); requires --web-dir; when empty, WebUI shares --listen (default: webListen in mogud.json)")
	// Never use a secret as a flag default: usage output prints defaults.
	token := flags.String("token", "", "private token for local clients on the private socket (prefer the MOGU_TOKEN environment variable)")
	backend := backendFlags(flags)
	autoBackends := flags.Bool("auto-backends", true, "discover additional local backends at startup when mogud.json omits backends (includes history scanning)")
	cwd := flags.String("cwd", "", "default project directory")
	idle := flags.Duration("idle-timeout", daemon.DefaultIdleTimeout, "override idleTimeout in mogud.json (0 disables all automatic writer release)")
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	showVersion := flags.Bool("version", false, "show project version")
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
	webDir := conf.WebDir
	if explicit["web-dir"] {
		webDir = strings.TrimSpace(*webDirFlag)
	}
	var webAddrs []string
	switch {
	case explicit["web-listen"]:
		if strings.TrimSpace(*webListenFlag) != "" {
			if webAddrs, err = parseListen(*webListenFlag); err != nil {
				return err
			}
		}
	case len(conf.WebListen) > 0:
		if webAddrs, err = parseListen(conf.WebListen...); err != nil {
			return fmt.Errorf("%s: webListen: %w", filepath.Join(dir, proto.DaemonConfigFile), err)
		}
	}
	if webDir == "" && len(webAddrs) > 0 {
		if !explicit["web-listen"] {
			return fmt.Errorf("%s: webListen requires webDir", filepath.Join(dir, proto.DaemonConfigFile))
		}
		return errors.New("--web-listen requires --web-dir")
	}
	var webHandler http.Handler
	if webDir != "" {
		webRoot, err := openWebDir(webDir)
		if err != nil {
			return err
		}
		defer webRoot.Close()
		webHandler = daemon.NewWebHandler(webRoot.FS())
	}
	unlock, err := lockState(dir)
	if err != nil {
		return err
	}
	defer unlock()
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
	var samePortWeb http.Handler
	if webHandler != nil && len(webAddrs) == 0 {
		samePortWeb = webHandler
	}
	s, err := daemon.New(daemon.Config{
		Token: *token, Cwd: *cwd, StateDir: dir, IdleTimeout: *idle,
		MaxIdleInstances: conf.MaxIdleInstances, MinIdleDuration: time.Duration(conf.MinIdleDuration),
		BackendConfigs: conf.Backends, BackendOverrides: backend.overrides,
		AutoBackends: *autoBackends, DefaultBackend: conf.DefaultBackend,
		HandoffBytes: budget, NoPlanUsage: *noUsage,
		Plugins: conf.Plugins, PluginHTTPProxy: conf.PluginHTTPProxy,
		WebUI: samePortWeb,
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
	var webLS []tcpListener
	if len(webAddrs) > 0 {
		if webLS, err = listenAll(webAddrs); err != nil {
			return err
		}
		defer closeListeners(webLS)
	}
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
	var webURLs []string
	if len(webLS) > 0 {
		webURLs = webURLsFromListeners(webLS)
		for _, l := range webLS {
			private = private || !l.loopback
		}
	} else if samePortWeb != nil {
		webURLs = webURLsFromListeners(ls)
	}
	e := proto.Endpoint{PID: os.Getpid(), URL: primaryURL(ls), URLs: urls, WebURLs: webURLs, Token: *token, Socket: socket, AgentDir: s.FileRoot(), StartedAt: time.Now().UnixMilli()}
	if err = endpoint.Write(dir, e); err != nil {
		return err
	}
	defer endpoint.Remove(dir, e.PID)
	fmt.Fprintf(out, "Mogu daemon started (%s)\n", version.Build())
	for _, u := range urls {
		fmt.Fprintf(out, "Listen:  %s\n", u)
	}
	if len(webURLs) > 0 {
		suffix := ""
		if len(webLS) == 0 {
			suffix = " (same port)"
		}
		for _, u := range webURLs {
			fmt.Fprintf(out, "WebUI:   %s%s\n", u, suffix)
		}
	} else {
		fmt.Fprintln(out, "WebUI:   disabled (pass --web-dir DIR to enable)")
	}
	fmt.Fprintf(out, "Socket:  %s\n", socket)
	if private {
		fmt.Fprintln(out, plainPrivateNote)
	}
	if proxy := s.PluginHTTPProxy(); proxy != "" {
		fmt.Fprintf(out, pluginProxyNote, proxy)
	}
	fmt.Fprintln(out, "\nCommands:\n  mogu          open terminal client\n  mogud pair    pair another device")
	httpd := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	localHTTPD := &http.Server{Handler: s.LocalHandler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	var webHTTPD *http.Server
	finished := make(chan error, len(ls)+len(webLS)+1)
	for _, l := range ls {
		go func() { finished <- httpd.Serve(l.Listener) }()
	}
	if len(webLS) > 0 {
		webHTTPD = &http.Server{Handler: webHandler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
		for _, l := range webLS {
			go func() { finished <- webHTTPD.Serve(l.Listener) }()
		}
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
	if webHTTPD != nil {
		_ = webHTTPD.Close()
	}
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
