package cli

import "testing"

func TestServeHosts(t *testing.T) {
	tests := []struct {
		host        string
		loopback    bool
		browserHost string
	}{
		{defaultServeHost, true, "localhost"},
		{"localhost", true, "localhost"},
		{"::1", true, "::1"},
		{"127.0.0.2", true, "127.0.0.2"},
		{"0.0.0.0", false, "localhost"},
		{"::", false, "localhost"},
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
