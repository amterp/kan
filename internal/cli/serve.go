package cli

import (
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"runtime"
	"strconv"

	"github.com/amterp/kan/internal/api"
	"github.com/amterp/ra"
)

func registerServe(parent *ra.Cmd, ctx *CommandContext) {
	cmd := ra.NewCmd("serve")
	cmd.SetDescription("Start web interface")

	ctx.ServePort, _ = ra.NewInt("port").
		SetOptional(true).
		SetDefault(5260).
		SetShort("p").
		SetFlagOnly(true).
		SetUsage("Port to listen on (auto-increments if unspecified and in use; errors out if explicitly set and unavailable)").
		Register(cmd)

	ctx.ServeHost, _ = ra.NewString("host").
		SetOptional(true).
		SetDefault(defaultServeHost).
		SetFlagOnly(true).
		SetUsage("Interface to listen on. The default accepts connections from this machine only; 0.0.0.0 accepts them from the network, with no authentication").
		Register(cmd)

	ctx.ServeAllowHosts, _ = ra.NewStringSlice("allow-host").
		SetOptional(true).
		SetFlagOnly(true).
		SetUsage("Extra host name browsers may reach the server by, such as a VPN or reverse-proxy name (repeatable)").
		Register(cmd)

	ctx.ServeNoOpen, _ = ra.NewBool("no-open").
		SetOptional(true).
		SetFlagOnly(true).
		SetUsage("Don't open browser automatically").
		Register(cmd)

	ctx.ServeUsed, _ = parent.RegisterCmd(cmd)
}

// defaultServeHost keeps the unauthenticated API off the network unless asked.
const defaultServeHost = "127.0.0.1"

func runServe(host string, allowHosts []string, port int, portExplicit bool, noOpen bool) {
	if host == "" {
		Fatal(fmt.Errorf("--host cannot be empty; use 0.0.0.0 to listen on every interface"))
	}

	app, err := NewApp(false)
	if err != nil {
		Fatal(err)
	}

	if err := app.RequireKan(); err != nil {
		Fatal(err)
	}

	creatorName, err := app.GetAuthor()
	if err != nil {
		Fatal(err)
	}

	ctx := &api.ProjectContext{
		Paths:        app.Paths,
		BoardStore:   app.BoardStore,
		CardStore:    app.CardStore,
		ProjectStore: app.ProjectStore,
		CardService:  app.CardService,
		BoardService: app.BoardService,
		Creator:      creatorName,
		ProjectRoot:  app.ProjectRoot,
	}

	handler := api.NewHandler(app.GlobalStore, ctx)

	// If user explicitly set --port, honor it exactly; otherwise auto-increment.
	var actualPort int
	if portExplicit {
		if err := checkPortAvailable(host, port); err != nil {
			Fatal(fmt.Errorf("cannot listen on %s: %w", net.JoinHostPort(host, strconv.Itoa(port)), err))
		}
		actualPort = port
	} else {
		actualPort = findAvailablePort(host, port)
	}

	server := api.NewServer(handler, api.ServerConfig{Host: host, Port: actualPort, AllowedHosts: allowHosts}, app.Paths.KanRoot())

	url := "http://" + net.JoinHostPort(browserHost(host), strconv.Itoa(actualPort))

	// Display styled server info
	content := fmt.Sprintf("Kan Web Server\n\n%s %s\n\nPress Ctrl+C to stop",
		RenderMuted("→"), RenderURL(url))
	fmt.Println(Box(content))

	if !isLoopbackHost(host) {
		PrintWarning("Listening on %s, not just this machine. Anyone who can reach that address can read and change "+
			"every board kan knows here, and run your boards' pattern hooks: there is no authentication. "+
			"Drop --host to serve this machine only.", host)
	}

	if !noOpen {
		openBrowser(url)
	}

	if err := server.Start(); err != nil {
		Fatal(err)
	}
}

// findAvailablePort tries ports starting from startPort until it finds one that's available.
func findAvailablePort(host string, startPort int) int {
	maxAttempts := 100
	for i := 0; i < maxAttempts; i++ {
		port := startPort + i
		if checkPortAvailable(host, port) == nil {
			return port
		}
	}
	// If we couldn't find a port after maxAttempts, return the original and let it fail naturally
	return startPort
}

// checkPortAvailable tries to listen on host:port, the address the server will use.
func checkPortAvailable(host string, port int) error {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return listener.Close()
}

// isLoopbackHost reports whether listening on host accepts connections from
// this machine only.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// browserHost returns the host to open in this machine's browser for a server
// listening on host. The default address reads better as localhost, and an
// address that means "every interface" is not one a browser can visit. Any
// other host is opened as given, since localhost may resolve elsewhere.
func browserHost(host string) string {
	if host == defaultServeHost || host == "localhost" {
		return "localhost"
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.IsUnspecified() {
		return "localhost"
	}
	return host
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	}
	if cmd != nil {
		_ = cmd.Start()
	}
}
