package cli

import (
	"net"
	"strconv"
	"testing"
)

func TestServeHosts(t *testing.T) {
	tests := []struct {
		host        string
		loopback    bool
		browserHost string
	}{
		{defaultServeHost, true, "localhost"},
		{"localhost", true, "localhost"},
		{"LOCALHOST.", true, "localhost"},
		{"127.0.0.1", true, "127.0.0.1"},
		{"::ffff:127.0.0.1", true, "::ffff:127.0.0.1"},
		{"::1", true, "::1"},
		{"127.0.0.2", true, "127.0.0.2"},
		{"0.0.0.0", false, "localhost"},
		{"::", false, "localhost"},
		{"::ffff:0.0.0.0", false, "localhost"},
		{"192.168.1.20", false, "192.168.1.20"},
		{"my-mac.local", false, "my-mac.local"},
	}
	for _, tt := range tests {
		if got := isLoopbackHost(tt.host); got != tt.loopback {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", tt.host, got, tt.loopback)
		}
		if got := browserHost(tt.host); got != tt.browserHost {
			t.Errorf("browserHost(%q) = %q, want %q", tt.host, got, tt.browserHost)
		}
	}
}

func TestServeListensOnLoopbackByDefault(t *testing.T) {
	if !isLoopbackHost(defaultServeHost) {
		t.Errorf("default host %q is reachable from the network", defaultServeHost)
	}
}

func closeListeners(listeners []net.Listener) {
	for _, ln := range listeners {
		_ = ln.Close()
	}
}

func TestBindServeListeners_ExplicitPortOccupiedFails(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port

	listeners, _, err := bindServeListeners("127.0.0.1", port, true)
	if err == nil {
		closeListeners(listeners)
		t.Fatalf("expected error binding occupied port %d", port)
	}
}

func TestBindServeListeners_AutoIncrementsPastOccupiedPort(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port

	listeners, gotPort, err := bindServeListeners("127.0.0.1", port, false)
	if err != nil {
		t.Fatalf("bindServeListeners auto-increment failed: %v", err)
	}
	defer closeListeners(listeners)

	if gotPort <= port {
		t.Errorf("bound port = %d, want > %d", gotPort, port)
	}
}

func TestBindServeListeners_LocalhostSkipsWildcardHolder(t *testing.T) {
	for _, holder := range []struct {
		name    string
		network string
		addr    string
	}{
		{"dual-stack wildcard", "tcp", ":0"},
		{"ipv4 wildcard", "tcp4", "0.0.0.0:0"},
	} {
		t.Run(holder.name, func(t *testing.T) {
			wildcard, err := net.Listen(holder.network, holder.addr)
			if err != nil {
				t.Fatal(err)
			}
			defer wildcard.Close()
			port := wildcard.Addr().(*net.TCPAddr).Port

			if listeners, _, err := bindServeListeners("localhost", port, true); err == nil {
				closeListeners(listeners)
				t.Fatalf("explicit localhost bind on %s port %d succeeded, want error", holder.name, port)
			}

			listeners, gotPort, err := bindServeListeners("localhost", port, false)
			if err != nil {
				t.Fatalf("localhost auto-increment past %s failed: %v", holder.name, err)
			}
			defer closeListeners(listeners)

			if gotPort <= port {
				t.Errorf("bound port = %d, want > %d (past %s)", gotPort, port, holder.name)
			}
		})
	}
}

func TestBindServeListeners_PortZeroReturnsAssignedPort(t *testing.T) {
	listeners, port, err := bindServeListeners("localhost", 0, true)
	if err != nil {
		t.Fatalf("bindServeListeners(localhost, 0) failed: %v", err)
	}
	defer closeListeners(listeners)

	if port <= 0 {
		t.Errorf("bound port = %d, want > 0", port)
	}
	for _, ln := range listeners {
		_, pStr, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if pStr != strconv.Itoa(port) {
			t.Errorf("listener %s has port %s, want %d", ln.Addr(), pStr, port)
		}
	}
}

func TestBindServeListeners_InvalidHostFailsImmediately(t *testing.T) {
	// 203.0.113.9 (TEST-NET-3) is not a local interface address, so bind fails
	// with EADDRNOTAVAIL rather than EADDRINUSE.
	listeners, _, err := bindServeListeners("203.0.113.9", 0, false)
	if err == nil {
		closeListeners(listeners)
		t.Fatal("expected error for non-local IP")
	}
	if isAddrInUse(err) {
		t.Errorf("got address-in-use for non-local IP: %v", err)
	}
}
