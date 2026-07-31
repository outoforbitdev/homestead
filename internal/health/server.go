package health

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Server is the agent's local-only health/status HTTP server
// (technical-design.md Section 4.6). It is bound to a loopback address by
// default and is never intended to be reachable off-host.
type Server struct {
	listener   net.Listener
	httpServer *http.Server
}

// NewServer binds a listener at bindAddress:port and constructs a Server
// serving Handler(status, stateStore, secretProvider) on it. It returns a
// descriptive error if binding fails, for example if the port is already
// in use, consistent with this project's fail-loudly-on-startup
// convention.
func NewServer(bindAddress string, port int, status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) (*Server, error) {
	addr := net.JoinHostPort(bindAddress, fmt.Sprintf("%d", port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("binding health server to %s: %w", addr, err)
	}

	return &Server{
		listener: listener,
		httpServer: &http.Server{
			Handler:      Handler(status, stateStore, secretProvider),
			ReadTimeout:  5 * time.Second,
			WriteTimeout: 5 * time.Second,
		},
	}, nil
}

// Addr returns the address the server is actually listening on, useful
// when port 0 was requested and the OS assigned an ephemeral port.
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// Start begins serving in a background goroutine and returns immediately.
// Any Serve error other than the expected http.ErrServerClosed (returned
// after Shutdown) is sent to errCh.
func (s *Server) Start(errCh chan<- error) {
	go func() {
		if err := s.httpServer.Serve(s.listener); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()
}

// Shutdown gracefully stops the server, waiting for in-flight requests to
// finish until ctx's deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
