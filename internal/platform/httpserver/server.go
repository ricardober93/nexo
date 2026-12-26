package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Server wraps an http.Server with graceful shutdown. Run stops accepting new
// connections on context cancellation, waits for in-flight requests up to
// ShutdownTimeout and force-closes the remaining connections on timeout.
type Server struct {
	HTTP            *http.Server
	ShutdownTimeout time.Duration
	Logger          *slog.Logger
	// Listener is optional; when nil the server listens on HTTP.Addr.
	Listener net.Listener
}

// Run starts the server and blocks until it fails or the context is cancelled.
func (s *Server) Run(ctx context.Context) error {
	if s == nil || s.HTTP == nil {
		return errors.New("httpserver: HTTP server is required")
	}
	if s.Listener == nil {
		ln, err := net.Listen("tcp", s.HTTP.Addr)
		if err != nil {
			return fmt.Errorf("listen: %w", err)
		}
		s.Listener = ln
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.HTTP.Serve(s.Listener)
	}()
	if s.Logger != nil {
		s.Logger.Info("http_server_started", "addr", s.address())
	}

	select {
	case err := <-serveErr:
		return normalizeServeError(err)
	case <-ctx.Done():
	}

	timeout := s.ShutdownTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if s.Logger != nil {
		s.Logger.Info("http_server_stopping", "timeout_ms", timeout.Milliseconds())
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	shutdownErr := s.HTTP.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		_ = s.HTTP.Close()
	}
	select {
	case err := <-serveErr:
		if shutdownErr == nil && err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-shutdownCtx.Done():
		_ = s.HTTP.Close()
		select {
		case err := <-serveErr:
			_ = err
		case <-time.After(time.Second):
		}
	}
	if shutdownErr != nil {
		return fmt.Errorf("graceful shutdown: %w", shutdownErr)
	}
	if s.Logger != nil {
		s.Logger.Info("http_server_stopped")
	}
	return nil
}

func (s *Server) address() string {
	if s.Listener != nil {
		return s.Listener.Addr().String()
	}
	return s.HTTP.Addr
}

func normalizeServeError(err error) error {
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
