package cli

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"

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
		SetUsage("Interface to listen on. The default (localhost) accepts connections from this machine only; 0.0.0.0 accepts them from the network, with no authentication").
		Register(cmd)

	ctx.ServeAllowHosts, _ = ra.NewStringSlice("allow-host").
		SetOptional(true).
		SetFlagOnly(true).
		SetUsage("Extra host name or origin (e.g. https://kan.example.com) browsers may reach the server by (repeatable)").
		Register(cmd)

	ctx.ServeNoOpen, _ = ra.NewBool("no-open").
		SetOptional(true).
		SetFlagOnly(true).
		SetUsage("Don't open browser automatically").
		Register(cmd)

	ctx.ServeUsed, _ = parent.RegisterCmd(cmd)
}

// defaultServeHost binds loopback on both IPv4 and IPv6 where available so
// http://localhost:<port> always reaches this server while staying off the LAN.
const defaultServeHost = "localhost"

func runServe(host string, allowHosts []string, port int, portExplicit bool, noOpen bool) {
	if strings.TrimSpace(host) == "" {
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

	listeners, actualPort, err := bindServeListeners(host, port, portExplicit)
	if err != nil {
		Fatal(fmt.Errorf("cannot listen on %s: %w", net.JoinHostPort(host, strconv.Itoa(port)), err))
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

	if err := server.Serve(listeners...); err != nil {
		Fatal(err)
	}
}

// bindServeListeners opens and returns the TCP listener(s) that serve will use.
// Keeping the listeners open eliminates the probe-then-bind race and lets -p 0
// report the OS-assigned port. When portExplicit is false, it auto-increments
// only on address-in-use errors so invalid hosts fail immediately.
func bindServeListeners(host string, port int, portExplicit bool) ([]net.Listener, int, error) {
	attempts := 100
	if portExplicit && port != 0 {
		attempts = 1
	} else if port == 0 {
		attempts = 10
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		candidate := port + i
		if port == 0 {
			candidate = 0
		}
		listeners, boundPort, err := listenHost(host, candidate)
		if err == nil {
			return listeners, boundPort, nil
		}
		lastErr = err
		if !isRetryablePortError(err, portExplicit) {
			return nil, 0, err
		}
	}
	return nil, 0, lastErr
}

// listenHost binds host:port. For "localhost", it binds both 127.0.0.1 and ::1
// (when IPv6 loopback is available) and checks for wildcard *:port holders so
// http://localhost:<port> cannot collide with another server on macOS/BSD.
func listenHost(host string, port int) ([]net.Listener, int, error) {
	if isLocalhostName(host) {
		return listenLocalhost(port)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, 0, err
	}
	return []net.Listener{ln}, ln.Addr().(*net.TCPAddr).Port, nil
}

func listenLocalhost(port int) ([]net.Listener, int, error) {
	// On macOS/BSD, binding 127.0.0.1:P succeeds even when another process holds
	// *:P or 0.0.0.0:P; probing both wildcards ensures we increment past them
	// rather than sharing or shadowing the port. Linux does not need this probe
	// (a wildcard holder already makes 127.0.0.1 fail with EADDRINUSE), and
	// probing wildcard there would falsely reject a port held on a non-loopback IP.
	if port != 0 && runtime.GOOS != "linux" {
		p := strconv.Itoa(port)
		for _, probe := range []struct{ network, addr string }{
			{"tcp", ":" + p},
			{"tcp4", "0.0.0.0:" + p},
		} {
			ln, err := net.Listen(probe.network, probe.addr)
			if err != nil {
				if isAddrInUse(err) {
					return nil, 0, err
				}
				continue
			}
			_ = ln.Close()
		}
	}

	l4, err4 := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err4 != nil && isAddrInUse(err4) {
		return nil, 0, err4
	}

	boundPort := port
	if l4 != nil {
		boundPort = l4.Addr().(*net.TCPAddr).Port
	}

	l6, err6 := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(boundPort)))
	if err6 != nil && isAddrInUse(err6) {
		if l4 != nil {
			_ = l4.Close()
		}
		return nil, 0, err6
	}

	var listeners []net.Listener
	if l4 != nil {
		listeners = append(listeners, l4)
	}
	if l6 != nil {
		if boundPort == 0 {
			boundPort = l6.Addr().(*net.TCPAddr).Port
		}
		listeners = append(listeners, l6)
	}
	if len(listeners) == 0 {
		if err4 != nil {
			return nil, 0, err4
		}
		return nil, 0, err6
	}
	return listeners, boundPort, nil
}

func isRetryablePortError(err error, portExplicit bool) bool {
	if isAddrInUse(err) {
		return true
	}
	// On Windows, Hyper-V/WSL reserved port ranges fail with WSAEACCES.
	if !portExplicit && runtime.GOOS == "windows" {
		msg := strings.ToLower(err.Error())
		return strings.Contains(msg, "forbidden by its access permissions")
	}
	return false
}

func isAddrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "only one usage of each socket address")
}

func isLocalhostName(host string) bool {
	return strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")
}

// isLoopbackHost reports whether listening on host accepts connections from
// this machine only.
func isLoopbackHost(host string) bool {
	if isLocalhostName(host) {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// browserHost returns the host to open in this machine's browser for a server
// listening on host. Wildcard addresses are not connectable in a browser, so
// they open as localhost; explicit addresses open as given so they always reach
// the exact interface bound.
func browserHost(host string) string {
	if isLocalhostName(host) {
		return "localhost"
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Unmap().IsUnspecified() {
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
