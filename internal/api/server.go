package api

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// Server wraps the HTTP server for the web frontend.
type Server struct {
	httpServer *http.Server
	watcher    *FileWatcher
	wsHub      *WebSocketHub
	watcherMu  sync.Mutex // Protects watcher during project switches
}

// ServerConfig says where the server listens and which names it answers to.
type ServerConfig struct {
	Host string // Interface to listen on, such as "127.0.0.1"
	Port int
	// AllowedHosts are extra names accepted in a request's Host header. See Guard.
	AllowedHosts []string
}

// NewServer creates a new server with the given handler, config, and kan root.
// kanRoot is the resolved .kan/ directory path. If empty, file watching is disabled.
func NewServer(handler *Handler, cfg ServerConfig, kanRoot string) *Server {
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	// Set up file watching and WebSocket if we have a kan root
	var watcher *FileWatcher
	var wsHub *WebSocketHub

	if kanRoot != "" {
		wsHub = NewWebSocketHub()
		mux.HandleFunc("GET /api/v1/ws", wsHub.ServeWS)

		var err error
		watcher, err = NewFileWatcher(kanRoot)
		if err != nil {
			log.Printf("Warning: failed to create file watcher: %v", err)
		} else {
			watcher.Subscribe(wsHub)
		}
	}

	host := cfg.Host
	if host == "" {
		host = "127.0.0.1"
	}

	var allowList []string
	if h := hostName(host); h != "" && h != "localhost" {
		if _, err := netip.ParseAddr(h); err != nil {
			allowList = append(allowList, "http://"+host)
		}
	}
	allowList = append(allowList, cfg.AllowedHosts...)
	wrapped := Logging(Guard(allowList, mux))

	s := &Server{
		httpServer: &http.Server{
			Addr:         net.JoinHostPort(host, strconv.Itoa(cfg.Port)),
			Handler:      wrapped,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 15 * time.Second,
		},
		watcher: watcher,
		wsHub:   wsHub,
	}

	// Set up callback to switch watcher when project changes
	handler.SetOnProjectSwitch(s.switchWatcher)

	return s
}

// Start begins listening for HTTP requests on the configured address. Blocks until shutdown.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

// Serve accepts HTTP requests on one or more pre-bound listeners. Blocks until shutdown.
func (s *Server) Serve(listeners ...net.Listener) error {
	if len(listeners) == 0 {
		return errors.New("no listeners provided")
	}

	// Start file watcher if available
	if s.watcher != nil {
		if err := s.watcher.Start(); err != nil {
			log.Printf("Warning: failed to start file watcher: %v", err)
		}
	}

	if len(listeners) == 1 {
		return s.httpServer.Serve(listeners[0])
	}

	errCh := make(chan error, len(listeners))
	for _, ln := range listeners {
		go func(l net.Listener) {
			errCh <- s.httpServer.Serve(l)
		}(ln)
	}

	var firstErr error
	for range listeners {
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) && firstErr == nil {
			firstErr = err
			_ = s.httpServer.Close()
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return http.ErrServerClosed
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	// Stop file watcher
	if s.watcher != nil {
		s.watcher.Stop()
	}

	return s.httpServer.Shutdown(ctx)
}

// Addr returns the address the server is listening on.
func (s *Server) Addr() string {
	return s.httpServer.Addr
}

// switchWatcher stops the current file watcher and starts a new one for the given kan root.
func (s *Server) switchWatcher(newKanRoot string) {
	s.watcherMu.Lock()
	defer s.watcherMu.Unlock()

	// Stop old watcher
	if s.watcher != nil {
		if err := s.watcher.Stop(); err != nil {
			log.Printf("Warning: failed to stop file watcher: %v", err)
		}
		s.watcher = nil
	}

	// Skip if no WebSocket hub (file watching disabled)
	if s.wsHub == nil {
		return
	}

	// Create and start new watcher
	watcher, err := NewFileWatcher(newKanRoot)
	if err != nil {
		log.Printf("Warning: failed to create file watcher for %s: %v", newKanRoot, err)
		return
	}

	watcher.Subscribe(s.wsHub)
	if err := watcher.Start(); err != nil {
		log.Printf("Warning: failed to start file watcher: %v", err)
		return
	}

	s.watcher = watcher
	log.Printf("File watcher switched to: %s", newKanRoot)
}
