package api

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amterp/kan/internal/model"
	"github.com/gorilla/websocket"
)

// startServer serves the test API the way kan serve does, middleware included.
func startServer(t *testing.T, api *testAPI, allowedHosts ...string) *httptest.Server {
	t.Helper()
	kanRoot := filepath.Join(api.tempDir, ".kan")
	if err := os.MkdirAll(kanRoot, 0755); err != nil {
		t.Fatal(err)
	}
	server := NewServer(api.handler, ServerConfig{Host: "127.0.0.1", AllowedHosts: allowedHosts}, kanRoot)
	ts := httptest.NewServer(server.httpServer.Handler)
	t.Cleanup(func() {
		ts.Close()
		if server.watcher != nil {
			server.watcher.Stop()
		}
	})
	return ts
}

type browserRequest struct {
	method  string
	path    string
	host    string // Host header; empty for the server's own address
	headers map[string]string
	body    string
}

func (br browserRequest) do(t *testing.T, ts *httptest.Server) *http.Response {
	t.Helper()
	method := br.method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequest(method, ts.URL+br.path, strings.NewReader(br.body))
	if err != nil {
		t.Fatal(err)
	}
	if br.host != "" {
		req.Host = br.host
	}
	for name, value := range br.headers {
		req.Header.Set(name, value)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestGuard_CrossOriginAPIRequests(t *testing.T) {
	api := setupTestAPI(t)
	api.createBoard(t, "main")
	ts := startServer(t, api)
	own := ts.URL // http://127.0.0.1:port
	card := `{"title":"from the browser"}`

	tests := []struct {
		name string
		req  browserRequest
		want int
	}{
		{"curl sends no origin", browserRequest{path: "/api/v1/boards"}, 200},
		{"own UI reads", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Sec-Fetch-Site": "same-origin"}}, 200},
		{"own UI writes", browserRequest{method: "POST", path: "/api/v1/boards/main/cards", body: card,
			headers: map[string]string{"Origin": own, "Sec-Fetch-Site": "same-origin"}}, 201},
		{"Vite dev proxy keeps the browser's Host and Origin", browserRequest{method: "POST", path: "/api/v1/boards/main/cards", body: card,
			host: "localhost:5173", headers: map[string]string{"Origin": "http://localhost:5173"}}, 201},
		{"another site reads", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Origin": "https://evil.example"}}, 403},
		{"another site writes", browserRequest{method: "POST", path: "/api/v1/boards/main/cards", body: card,
			headers: map[string]string{"Origin": "https://evil.example", "Content-Type": "text/plain"}}, 403},
		{"another site deletes a board", browserRequest{method: "DELETE", path: "/api/v1/boards/main",
			headers: map[string]string{"Origin": "https://evil.example"}}, 403},
		{"another site's preflight", browserRequest{method: "OPTIONS", path: "/api/v1/boards/main/cards",
			headers: map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "POST"}}, 403},
		{"another local port", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Origin": "http://127.0.0.1:1"}}, 403},
		{"sandboxed page", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Origin": "null"}}, 403},
		{"another site embeds a GET", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}, 403},
		{"another local port embeds a GET", browserRequest{path: "/api/v1/boards", headers: map[string]string{"Sec-Fetch-Site": "same-site"}}, 403},
		{"link from another site opens the UI", browserRequest{path: "/", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := tt.req.do(t, ts)
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			for name := range resp.Header {
				if strings.HasPrefix(name, "Access-Control-") {
					t.Errorf("response grants cross-origin access with %s", name)
				}
			}
		})
	}

	if !api.boardStore.Exists("main") {
		t.Fatal("a cross-origin request deleted the board")
	}
	cards, err := api.cardStore.List("main")
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 {
		t.Errorf("board has %d cards, want the 2 same-origin ones", len(cards))
	}
}

func TestGuard_HostHeader(t *testing.T) {
	api := setupTestAPI(t)
	api.createBoard(t, "main")
	ts := startServer(t, api, "kan.tailnet.example")
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		host string
		want int
	}{
		{"localhost:5260", 200},
		{"LOCALHOST.:5260", 200},
		{"127.0.0.1:5260", 200},
		{"[::1]:5260", 200},
		{"192.168.1.20:5260", 200},
		{hostname + ":5260", 200},
		{"kan.tailnet.example", 200},
		{"rebind.evil.example:5260", 403},
		{"localhost.evil.example:5260", 403},
		{"evil.example", 403},
	}
	for _, tt := range tests {
		for _, path := range []string{"/api/v1/boards", "/"} {
			resp := browserRequest{path: path, host: tt.host}.do(t, ts)
			if resp.StatusCode != tt.want {
				t.Errorf("Host %q on %s: status = %d, want %d", tt.host, path, resp.StatusCode, tt.want)
			}
		}
	}
}

func TestGuard_ResponseHeaders(t *testing.T) {
	api := setupTestAPI(t)
	ts := startServer(t, api)

	for _, path := range []string{"/", "/api/v1/boards"} {
		resp := browserRequest{path: path}.do(t, ts)
		for name, want := range map[string]string{
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "DENY",
			"Cross-Origin-Resource-Policy": "same-origin",
			"Content-Security-Policy":      "frame-ancestors 'none'",
		} {
			if got := resp.Header.Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", path, name, got, want)
			}
		}
	}
}

func TestGuard_OversizedBody(t *testing.T) {
	api := setupTestAPI(t)
	api.createBoard(t, "main")
	ts := startServer(t, api)

	body := `{"title":"big","description":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}`
	resp := browserRequest{method: "POST", path: "/api/v1/boards/main/cards", body: body}.do(t, ts)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}
	if cards, _ := api.cardStore.List("main"); len(cards) != 0 {
		t.Errorf("oversized request created %d cards", len(cards))
	}
}

func TestWebSocket_Origin(t *testing.T) {
	api := setupTestAPI(t)
	ts := startServer(t, api)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/ws"

	tests := []struct {
		name    string
		origin  string
		connect bool
	}{
		{"no origin", "", true},
		{"own UI", ts.URL, true},
		{"another site", "https://evil.example", false},
		{"another local port", "http://127.0.0.1:1", false},
		{"sandboxed page", "null", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.origin != "" {
				header.Set("Origin", tt.origin)
			}
			conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
			if !tt.connect {
				if err == nil {
					conn.Close()
					t.Fatal("cross-origin WebSocket connected")
				}
				if resp == nil || resp.StatusCode != http.StatusForbidden {
					t.Fatalf("want a 403 handshake response, got %v (%v)", resp, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			_, msg, err := conn.ReadMessage()
			if err != nil || !bytes.Contains(msg, []byte(`"connected"`)) {
				t.Fatalf("want the connected message, got %q (%v)", msg, err)
			}
		})
	}
}

// The upgrader refuses a foreign origin by itself, for a hub mounted without Guard.
func TestWebSocket_OriginWithoutGuard(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(NewWebSocketHub().ServeWS))
	defer ts.Close()

	header := http.Header{"Origin": {"https://evil.example"}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), header)
	if err == nil {
		conn.Close()
		t.Fatal("cross-origin WebSocket connected")
	}
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// Encoded dots and separators survive the mux's path cleaning and arrive in the
// handler decoded, so each request below names a file outside its board or
// cards directory. None may read, change or delete anything.
func TestPathTraversal(t *testing.T) {
	api := setupTestAPI(t)
	api.createBoard(t, "main")
	// A second board, so that the rule against deleting the last board is not
	// what refuses the DELETE requests.
	api.createBoard(t, "spare")
	ts := startServer(t, api)

	// Real board and card files, so that only the name check stands between a
	// request and the files planted outside the board.
	const secret = "TOP-SECRET"
	api.createBoard(t, "donor")
	if err := api.cardStore.Create("donor", &model.Card{ID: "stolen", Alias: "stolen", Title: secret, Column: "backlog"}); err != nil {
		t.Fatal(err)
	}
	donor := filepath.Join(api.tempDir, ".kan", "boards", "donor")
	boardFile := readFile(t, filepath.Join(donor, "config.toml"))
	cardFile := readFile(t, filepath.Join(donor, "cards", "stolen.json"))
	if err := os.RemoveAll(donor); err != nil {
		t.Fatal(err)
	}
	// .kan/config.toml makes ".kan" itself pass for a board named "..".
	writeFile(t, filepath.Join(api.tempDir, ".kan", "config.toml"), boardFile)
	writeFile(t, filepath.Join(api.tempDir, "outside", "config.toml"), boardFile)
	writeFile(t, filepath.Join(api.tempDir, "outside", "cards", "stolen.json"), cardFile)
	writeFile(t, filepath.Join(api.tempDir, "stolen.json"), cardFile)
	before := snapshotTree(t, api.tempDir)

	restore := `{"column":"backlog","position":0,"card":{"id":"../../../../planted","alias":"planted","title":"x"}}`
	attacks := []browserRequest{
		{method: "GET", path: "/api/v1/boards/%2e%2e"},
		{method: "DELETE", path: "/api/v1/boards/%2e%2e"},
		{method: "GET", path: "/api/v1/boards/..%2f..%2foutside"},
		{method: "DELETE", path: "/api/v1/boards/..%2f..%2foutside"},
		{method: "DELETE", path: "/api/v1/boards/..%5c..%5coutside"},
		{method: "GET", path: "/api/v1/boards/..%2f..%2foutside/cards"},
		{method: "POST", path: "/api/v1/boards/..%2f..%2foutside/cards", body: `{"title":"planted"}`},
		{method: "POST", path: "/api/v1/boards/..%2f..%2foutside/columns", body: `{"name":"planted"}`},
		{method: "GET", path: "/api/v1/boards/..%2f..%2foutside/cards/stolen"},
		{method: "DELETE", path: "/api/v1/boards/..%2f..%2foutside/cards/stolen"},
		{method: "GET", path: "/api/v1/boards/main%2f..%2fmain/cards"},
		{method: "GET", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen"},
		{method: "GET", path: "/api/v1/boards/main/cards/%2e%2e%2f%2e%2e%2f%2e%2e%2f%2e%2e%2fstolen"},
		{method: "PUT", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen", body: `{"title":"changed"}`},
		{method: "DELETE", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen"},
		{method: "PATCH", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen/move", body: `{"column":"done"}`},
		{method: "POST", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen/comments", body: `{"body":"changed"}`},
		{method: "DELETE", path: "/api/v1/boards/main/cards/..%2f..%2f..%2f..%2fstolen/comments/c1"},
		{method: "POST", path: "/api/v1/boards/main/cards/restore", body: restore},
		{method: "POST", path: "/api/v1/boards/main/cards", body: `{"title":"child","parent":"../../../../stolen"}`},
		{method: "GET", path: "/api/v1/linked-cards/..%2f..%2foutside:stolen"},
		{method: "GET", path: "/api/v1/linked-cards/test-board-id:..%2f..%2f..%2f..%2fstolen"},
		{method: "GET", path: "/..%2f..%2f..%2fstolen.json"},
	}
	for _, attack := range attacks {
		t.Run(attack.method+" "+attack.path, func(t *testing.T) {
			resp := attack.do(t, ts)
			body, _ := io.ReadAll(resp.Body)
			if strings.Contains(string(body), secret) {
				t.Errorf("response leaks a file outside the board: %s", body)
			}
			// A linked-card lookup answers 200 with "absent" for a ref it cannot find.
			if resp.StatusCode < 300 && !strings.HasPrefix(attack.path, "/api/v1/linked-cards/") {
				t.Errorf("status = %d, want a refusal; body: %s", resp.StatusCode, body)
			}
		})
	}

	after := snapshotTree(t, api.tempDir)
	for path, content := range before {
		got, ok := after[path]
		if !ok {
			t.Errorf("%s was deleted", path)
		} else if got != content {
			t.Errorf("%s was changed", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was created", path)
		}
	}
}

func TestPathTraversal_RejectedAsBadRequest(t *testing.T) {
	api := setupTestAPI(t)
	api.createBoard(t, "main")

	for _, path := range []string{"/api/v1/boards/%2e%2e", "/api/v1/boards/..%2fmain"} {
		w := api.request("GET", path, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status = %d, want 400", path, w.Code)
		}
	}
}

func TestNewServer_ListensOnConfiguredHost(t *testing.T) {
	api := setupTestAPI(t)
	server := NewServer(api.handler, ServerConfig{Host: "127.0.0.1", Port: 5260}, "")
	if got := server.Addr(); got != "127.0.0.1:5260" {
		t.Errorf("Addr() = %q, want 127.0.0.1:5260", got)
	}
	server = NewServer(api.handler, ServerConfig{Host: "::1", Port: 5260}, "")
	if got := server.Addr(); got != "[::1]:5260" {
		t.Errorf("Addr() = %q, want [::1]:5260", got)
	}
}
