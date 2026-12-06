package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

const usage = `TablePro Go

用法:
  tablepro-go [选项]           打开图形界面
  tablepro-go --mcp            以 MCP 服务器运行（stdio JSON-RPC，只读）
  tablepro-go --job=<路径>     运行一份作业配方（供 cron / 任务计划调用）
  tablepro-go --serve          以浏览器可访问的服务器运行（需先设置口令）

选项:
  --port=<n>         HTTP API 服务器端口（默认随机，日志会打印实际端口）
  --config=<path>    连接列表文件路径（默认用户数据目录的 connections.json）
  --passcode=<path>  本地口令存储路径（默认用户数据目录的 passcode.json）
  --job=<path>       作业配方 JSON；执行完即退出（0=全部成功，1=有步骤失败，2=配方/用法错误）
  --dry-run          与 --job 连用：只校验并报告计划，不写任何数据
  --serve            服务器模式：不打开窗口，用浏览器访问（默认只读，需登录）
  --listen=<addr>    服务器模式的监听地址（默认 127.0.0.1:8765）
  --serve-writes     服务器模式允许写接口（默认只放行只读白名单）
  --list             命令行：列出已保存的连接（id、名称、类型）后退出
  --sql=<语句>       命令行：在 --conn 的连接上执行一条只读查询后退出
  --table=<表>       命令行：导出 --conn 上的一张表后退出（与 --sql 二选一）
  --conn=<id>        命令行：目标连接 id（--sql/--table 必需）
  --database=<名>    命令行：目标数据库（可选）
  --schema=<名>      命令行：目标 schema（--table 可选，缺省用引擎默认）
  --limit=<n>        命令行：行数上限（默认 200，最大 10000）
  --format=<格式>    命令行：table|json|csv（默认 table）
  --url=<链接>       打开一条 tabula:// 深度链接（open/query）后退出
  --register-url-scheme   把 tabula:// 协议关联到本程序（当前用户，Windows 注册表）
  --unregister-url-scheme 取消上面的关联
  --version          打印版本与构建信息后退出（报告问题时会用到）
  --help, -h          显示本帮助

作业配方只看已保存的连接 ID，不读取任何口令；凭据仍只在连接存储里。
--mcp 的多种拼写（--mcp=true/--mcp=1/-mcp=...）由 flag 包原生处理。
命令行三选一（--list/--sql/--table），语句一律走只读通道，改数据仍归交互界面。
`

// cliOptions is what one startup command line resolves to.
type cliOptions struct {
	mcp          bool
	jobPath      string
	dryRun       bool
	apiPort      int
	configPath   string
	passcodePath string
	// W16: the server form.
	serve       bool
	listen      string
	serveWrites bool
	// The command-line form of the cli built-in extension (cli_tool.go).
	cliList     bool
	cliSQL      string
	cliTable    string
	cliConn     string
	cliDatabase string
	cliSchema   string
	cliLimit    int
	cliFormat   string
	// The deep-link form (deeplink.go) and the protocol registration.
	cliURL           string
	registerScheme   bool
	unregisterScheme bool
	// args are the positional arguments the flag package left over. A bare
	// tabula:// link is one of them: the operating system hands the whole URL
	// to the executable without a flag.
	args []string
}

// parseFlags resolves the command line with the flag package. -h prints the
// usage and exits 0; anything unparsable returns an error the caller turns
// into an exit-2 message.
func parseFlags() (cliOptions, error) {
	opts := cliOptions{}
	port := ""
	config := ""
	passcode := ""
	mcp := false
	fs := flag.NewFlagSet("tablepro-go", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // -h and errors print via our own calls below
	fs.Usage = func() { fmt.Print(usage) }
	fs.StringVar(&port, "port", "", "")
	fs.StringVar(&config, "config", "", "")
	fs.StringVar(&passcode, "passcode", "", "")
	fs.BoolVar(&mcp, "mcp", false, "")
	job := ""
	dryRun := false
	fs.StringVar(&job, "job", "", "")
	fs.BoolVar(&dryRun, "dry-run", false, "")
	// W15: --version prints the build identity and exits. It is the one flag a
	// private distribution needs for "which build is this?" in a bug report.
	showVersion := false
	fs.BoolVar(&showVersion, "version", false, "")
	// W16: the server form.
	serve := false
	listen := ""
	serveWrites := false
	fs.BoolVar(&serve, "serve", false, "")
	fs.StringVar(&listen, "listen", "", "")
	fs.BoolVar(&serveWrites, "serve-writes", false, "")
	// The command-line form: one action, one answer, no window.
	fs.BoolVar(&opts.cliList, "list", false, "")
	fs.StringVar(&opts.cliSQL, "sql", "", "")
	fs.StringVar(&opts.cliTable, "table", "", "")
	fs.StringVar(&opts.cliConn, "conn", "", "")
	fs.StringVar(&opts.cliDatabase, "database", "", "")
	fs.StringVar(&opts.cliSchema, "schema", "", "")
	fs.IntVar(&opts.cliLimit, "limit", 0, "")
	fs.StringVar(&opts.cliFormat, "format", "", "")
	fs.StringVar(&opts.cliURL, "url", "", "")
	fs.BoolVar(&opts.registerScheme, "register-url-scheme", false, "")
	fs.BoolVar(&opts.unregisterScheme, "unregister-url-scheme", false, "")
	err := fs.Parse(os.Args[1:])
	if err == flag.ErrHelp {
		os.Exit(0)
	}
	if err != nil {
		return opts, err
	}
	if showVersion {
		info := CurrentBuild()
		fmt.Printf("%s %s (%s, %s/%s, %s)\n",
			"TablePro Go", info.Version, info.Commit, info.OS, info.Arch, info.Go)
		os.Exit(0)
	}
	// The flag package's bool accepts every spelling the old hand-rolled
	// switch did (bare -mcp, --mcp=true, --mcp=1, -mcp=false).
	opts.mcp = mcp
	opts.jobPath = job
	opts.dryRun = dryRun
	if port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return opts, fmt.Errorf("invalid --port %q: want 1-65535", port)
		}
		opts.apiPort = n
	}
	opts.configPath = config
	opts.passcodePath = passcode
	opts.serve = serve
	opts.listen = listen
	opts.serveWrites = serveWrites
	opts.args = fs.Args()
	return opts, nil
}

// randomToken returns 32 random bytes, hex encoded. Hex keeps the value safe to
// splice straight into the injected <script> tag.
func randomToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func main() {
	// Engines this binary does not compile can still be used through a plugin
	// process (plugins.go). Read the declarations once, before any connection opens.
	for _, err := range plugins.Load() {
		log.Printf("plugin: %v", err)
	}

	// `tablepro-go --mcp` runs as an MCP server over stdio instead of opening the
	// window. An MCP client launches this binary as a child process and speaks
	// JSON-RPC on its pipes, so the flag has to be handled before any UI starts.
	opts, err := parseFlags()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Print(usage)
		os.Exit(2)
	}

	if opts.mcp {
		svc := newAppWithPaths(opts.configPath, opts.passcodePath)
		// A saved connection is only a config; a tool needs a live one. Connect
		// every saved connection up front, reporting each failure on stderr (the
		// protocol owns stdout) and continuing with whatever did connect.
		for _, err := range svc.ConnectSavedConnections() {
			fmt.Fprintf(os.Stderr, "mcp: %v\n", err)
		}
		// A child process has no UI, so no write confirmation can be answered:
		// the server is read-only here by construction.
		if err := svc.RunMCPStdio(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "mcp: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// W7: a scheduled job runs headless and exits. The recipe is validated before
	// any connection opens, so a broken schedule fails as a config error (exit 2)
	// rather than as a database error (exit 1) — the two send an operator to
	// different places at 3am.
	if opts.jobPath != "" {
		recipe, err := LoadJobRecipe(opts.jobPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "job: %v\n", err)
			os.Exit(2)
		}
		svc := newAppWithPaths(opts.configPath, opts.passcodePath)
		// The job's steps address saved connections by id; connecting them up
		// front is the same contract the MCP path uses.
		for _, err := range svc.ConnectSavedConnections() {
			fmt.Fprintf(os.Stderr, "job: 连接失败（该步骤会报错）: %v\n", err)
		}
		res := svc.RunJob(recipe, opts.dryRun, nil)
		// The summary goes to stdout so a cron wrapper can capture it; per-step
		// diagnostics already went to the log.
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		svc.DisconnectAll()
		os.Exit(jobExitCode(res))
	}

	// The protocol registration is a per-user setting, not a run: it needs no
	// app and no window, so it is answered before anything else is built.
	if opts.registerScheme || opts.unregisterScheme {
		if opts.registerScheme && opts.unregisterScheme {
			fmt.Fprintln(os.Stderr, "链接协议: --register-url-scheme 与 --unregister-url-scheme 只能选一个")
			os.Exit(2)
		}
		var err error
		if opts.registerScheme {
			err = registerURLScheme()
		} else {
			err = unregisterURLScheme()
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "链接协议: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// A deep link from outside — `--url=<链接>` or the bare tabula:// argument an
	// operating system hands to the executable — runs headless and prints what
	// it did. A running window is not needed for the link to be answered.
	if raw, ok := opts.deepLink(); ok {
		svc := newAppWithPaths(opts.configPath, opts.passcodePath)
		code := runDeepLink(svc, raw)
		svc.DisconnectAll()
		os.Exit(code)
	}

	// The command-line form of the cli extension: one answer on stdout, then
	// exit. It never opens a window, so it is resolved before the GUI app and
	// before the API listener exists.
	if opts.cliActive() {
		req, err := parseCLIRequest(opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cli: %v\n", err)
			fmt.Print(usage)
			os.Exit(2)
		}
		svc := newAppWithPaths(opts.configPath, opts.passcodePath)
		code := runCLITool(svc, req)
		svc.DisconnectAll()
		os.Exit(code)
	}

	svc := newAppWithPaths(opts.configPath, opts.passcodePath)

	// Minted per process, so a page cached from an earlier run — or served by
	// another instance — keeps a stale value and is refused.
	token, err := randomToken()
	if err != nil {
		log.Fatal("Failed to mint API token:", err)
	}
	svc.apiToken = token

	// W16: the server form does not open a window; it serves the API in front of a
	// login and blocks until the process is signalled.
	if opts.serve {
		if err := runServe(svc, opts); err != nil {
			log.Fatal(err)
		}
		return
	}

	addr := "127.0.0.1:0"
	if opts.apiPort > 0 {
		addr = fmt.Sprintf("127.0.0.1:%d", opts.apiPort)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal("Failed to start API server:", err)
	}
	apiPort := listener.Addr().(*net.TCPAddr).Port
	log.Printf("HTTP API server on port %d", apiPort)

	svc.startHTTPServerOnListener(listener)

	wailsApp := application.New(application.Options{
		Name:        "TablePro Go",
		Icon:        appIconPNG, // taskbar/window/exe icon: one artwork, tools/iconfamily
		Description: "A fast, native database client built with Go and Wails.",
		Services: []application.Service{
			application.NewService(svc),
		},
		Assets: application.AssetOptions{
			Handler: &injectHandler{
				inner:  application.AssetFileServerFS(assets),
				inject: fmt.Sprintf("<script>window.__API_PORT__=%d;window.__API_TOKEN__=%q;</script>", apiPort, token),
			},
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		// A second instance (an tabula:// link handed to a running window by the
		// operating system) forwards its arguments to this one and exits, so the
		// link opens in the window the user already has.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:       "com.bengz.tablepro.go",
			ExitCode:       0,
			AdditionalData: map[string]string{"origin": "tablepro-go"},
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				for _, arg := range data.Args {
					if isTabulaURL(arg) {
						svc.HandleDeepLink(arg)
					}
				}
			},
		},
	})

	// From here on a link is emitted to the window as it arrives; the queue in
	// deepLinkDelivery is only for the cold start below.
	svc.links.setEmitter(func(name string, data any) {
		wailsApp.Event.Emit(name, data)
	})

	// A cold start with the link as its argument: the window does not exist yet,
	// so the link is queued and the page drains it on mount.
	if raw, ok := opts.deepLink(); ok {
		svc.HandleDeepLink(raw)
	}

	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "TablePro Go",
		MinWidth:  800,
		MinHeight: 600,
		Width:     1200,
		Height:    800,
		URL:       "/",
	})

	if err := wailsApp.Run(); err != nil {
		log.Fatal(err)
	}

	// The Wails run has ended: release the API listener, the connections and
	// every transaction the tabs left open. Without this the process keeps a
	// bound socket and its server-side transactions alive after the window is
	// gone (TP-08).
	svc.Shutdown(context.Background())
}
