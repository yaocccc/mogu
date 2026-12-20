// Command mogu connects a terminal to an already running mogud.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/version"
)

func run(args []string, out, stderr io.Writer) error {
	f := flag.NewFlagSet("mogu", flag.ContinueOnError)
	f.SetOutput(stderr)
	var address, token string
	var opts tui.Options
	var check, showVersion bool
	f.StringVar(&address, "url", "", "daemon WebSocket URL (MOGU_URL or, interactively, the last connected daemon; otherwise local discovery)")
	f.StringVar(&token, "token", "", "daemon access token (prefer MOGU_TOKEN)")
	f.StringVar(&opts.Cwd, "cwd", "", "project directory on the daemon host")
	f.StringVar(&opts.File, "session", "", "open this session on the daemon host")
	f.BoolVar(&opts.Continue, "continue", false, "open the most recent session in this project")
	f.BoolVar(&opts.Continue, "c", false, "alias for --continue")
	f.BoolVar(&check, "check", false, "check connection without entering the TUI")
	f.BoolVar(&showVersion, "version", false, "print project and protocol versions")
	if err := f.Parse(args); err != nil {
		return err
	}
	if showVersion {
		fmt.Fprintf(out, "mogu %s (protocol %d)\n", version.Build(), proto.Version)
		return nil
	}
	if f.NArg() != 0 || opts.File != "" && opts.Continue {
		return errors.New("unexpected arguments (use --session or --continue, not both)")
	}
	// The UI language also covers the messages printed before the TUI starts.
	lang := config.LoadLanguage()
	// connectTarget dials one resolved target and checks its protocol.
	connectTarget := func(ctx context.Context, target client.Target) (*client.Client, proto.DaemonInfo, error) {
		var info proto.DaemonInfo
		var c *client.Client
		var err error
		if target.Local {
			c, err = client.DialLocal(ctx, target.URL, target.Token, target.Socket)
		} else {
			c, err = client.Dial(ctx, target.URL, target.Token)
		}
		if err != nil {
			return nil, info, err
		}
		err = c.Call(ctx, proto.MethodDaemonInfo, nil, &info)
		if err == nil && info.Protocol != proto.Version {
			err = fmt.Errorf(lang.Text("unsupported daemon protocol %d (expected %d)", "不支持的 daemon 协议版本 %d（需要 %d）"), info.Protocol, proto.Version)
		}
		if err != nil {
			c.Close()
			return nil, info, err
		}
		return c, info, nil
	}
	// opts.Connect builds the dialer of a daemon chosen in the TUI's daemon
	// menu: this machine's daemon by local discovery (never MOGU_URL), or a
	// remote address with its paired device credential.
	opts.Connect = func(t tui.DaemonTarget) tui.Dialer {
		return func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
			if t.Local {
				target, err := client.DiscoverLocal()
				if err != nil {
					return nil, proto.DaemonInfo{}, err
				}
				return connectTarget(ctx, target)
			}
			if !client.AddressAllowed(t.URL) {
				return nil, proto.DaemonInfo{}, errRemoteTransport
			}
			return connectTarget(ctx, client.Target{URL: t.URL, Token: t.Token})
		}
	}
	opts.LocalAddress = func() string {
		local, err := client.DiscoverLocal()
		if err != nil {
			return ""
		}
		return local.URL
	}
	opts.WorkDir, _ = os.Getwd()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start, err := connectStartup(ctx, address, token, check, opts.File != "" || opts.Continue, lang, connectTarget)
	if err != nil && start.notice != "" {
		return fmt.Errorf("%s: %w", start.notice, err)
	}
	if errors.Is(err, endpoint.ErrNotRunning) {
		return errors.New(lang.Text("daemon is not running; start mogud in another terminal first",
			"daemon 未运行，请先在另一个终端启动 mogud"))
	}
	if err != nil {
		return fmt.Errorf(lang.Text("cannot connect to the daemon; check that mogud is running and the address and token are correct: %w",
			"无法连接 daemon，请确认 mogud 正在运行且地址和 token 正确：%w"), err)
	}
	c, info := start.c, start.info
	defer c.Close()
	opts.DaemonLocal = start.local
	opts.RefusedDaemon = start.refused
	if check {
		return json.NewEncoder(out).Encode(info)
	}
	if opts.Cwd == "" {
		if opts.DaemonLocal {
			opts.Cwd, err = os.Getwd()
			if err != nil {
				return err
			}
		} else {
			opts.Cwd = info.DefaultCwd
			// The daemon may be on this machine: a registered project
			// containing our directory is preferred to its default.
			if wd, werr := os.Getwd(); werr == nil {
				opts.LocalCwd = wd
			}
		}
	}
	appearance := config.ReadPreferences()
	opts.Theme, opts.Keys, err = appearance.Load()
	if err != nil {
		return fmt.Errorf(lang.Text("load client preferences: %w", "读取客户端偏好失败：%w"), err)
	}
	opts.Theme.Language = lang
	opts.ThemeName = appearance.ThemeName()
	opts.Dashboard, opts.DashboardWelcome = appearance.DashboardPrefs()
	// Keep connection notices first, followed by preference fallbacks.
	notices := []string{start.notice}
	warn := func(err error, en, zh string) {
		if err != nil {
			notices = append(notices, err.Error()+lang.Text(en, zh))
		}
	}
	position, err := appearance.SidebarPosition()
	opts.SidebarRight = position == "right"
	warn(err, "; the sidebar uses the default position (left)", "；侧栏使用默认位置（左侧）")
	opts.SummaryPinned, err = appearance.SummaryPinned()
	warn(err, "; session summaries start unpinned", "；会话摘要默认不固定")
	opts.HiddenPluginSidebar, err = appearance.HiddenPluginSidebar()
	warn(err, "; all plugin sidebar items are shown", "；显示全部插件侧栏项")
	opts.LinkClick, err = appearance.LinkClick()
	warn(err, "; clicking files and links opens them", "；点击文件和链接时打开")
	opts.TerminalMode, err = appearance.TerminalMode()
	warn(err, "; the terminal will float", "；终端使用悬浮模式")
	opts.TerminalWidth, opts.TerminalHeight, err = appearance.TerminalSize()
	warn(err, "; invalid terminal dimensions default to 85%", "；无效的终端宽度或高度按 85% 处理")
	opts.Theme.MessageStyle, err = appearance.MessageStyle()
	warn(err, "; messages use style2", "；消息列表使用 style2")
	if start.notice == "" {
		if config.SaveLastDaemon(c.URL(), opts.DaemonLocal) != nil {
			notices[0] = lang.Text("Could not remember this daemon", "无法记住此 daemon")
		} else {
			notices = notices[1:]
		}
	}
	opts.Notice = strings.Join(notices, " · ")
	m := tui.New(ctx, c, info, start.dial, opts)
	defer m.CloseTerminal()
	closeImages := m.EnableImagePreview(out)
	defer closeImages()
	// However the program ends, never leave the terminal with a hand pointer.
	defer fmt.Fprint(out, ansi.SetPointerShape("default"))
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithOutput(out)).Run()
	return err
}
func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "mogu:", err)
		os.Exit(1)
	}
}
