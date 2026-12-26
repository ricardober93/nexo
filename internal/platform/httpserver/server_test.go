package httpserver

import (
	"context"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func freeListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln
}

func TestServerGracefulShutdownFinishesInFlightRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		startedOnce.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("done"))
	})
	ln := freeListener(t)
	server := &Server{
		HTTP:            &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second},
		ShutdownTimeout: 2 * time.Second,
		Listener:        ln,
	}
	baseURL := "http://" + ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	before := runtime.NumGoroutine()
	go func() { runErr <- server.Run(ctx) }()

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	waitForStatus(t, client, baseURL+"/ok", http.StatusOK)

	slowDone := make(chan error, 1)
	go func() {
		resp, err := client.Get(baseURL + "/slow")
		if err != nil {
			slowDone <- err
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			slowDone <- err
			return
		}
		if resp.StatusCode != http.StatusOK || string(body) != "done" {
			slowDone <- &statusError{status: resp.StatusCode, body: string(body)}
			return
		}
		slowDone <- nil
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("slow request did not start")
	}

	cancel()
	// The listener stops accepting new connections while /slow is in flight.
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err := client.Get(baseURL + "/ok")
		if err != nil {
			break
		}
		_ = resp.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("server still accepted new connections after shutdown started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-runErr:
		t.Fatalf("Run returned before in-flight request finished: %v", err)
	default:
	}
	close(release)
	if err := <-slowDone; err != nil {
		t.Fatalf("in-flight request failed: %v", err)
	}
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run() did not return after in-flight request finished")
	}
	client.CloseIdleConnections()
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+3 {
		t.Fatalf("goroutines leaked: before=%d after=%d", before, after)
	}
}

func TestServerShutdownTimeoutForceCloses(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	ln := freeListener(t)
	server := &Server{
		HTTP:            &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second},
		ShutdownTimeout: 50 * time.Millisecond,
		Listener:        ln,
	}
	baseURL := "http://" + ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- server.Run(ctx) }()

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	waitForStatus(t, client, baseURL+"/ok", http.StatusNotFound)
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		resp, err := client.Get(baseURL + "/slow")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("slow request did not start")
	}
	cancel()
	select {
	case err := <-runErr:
		if err == nil || !strings.Contains(err.Error(), "graceful shutdown") {
			t.Fatalf("Run() error = %v, want graceful shutdown timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run() did not respect shutdown timeout")
	}
	select {
	case <-requestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out request was not force closed")
	}
}

type statusError struct {
	status int
	body   string
}

func (e *statusError) Error() string {
	return "unexpected status " + http.StatusText(e.status) + ": " + e.body
}

func waitForStatus(t *testing.T, client *http.Client, url string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == want || (want == http.StatusNotFound && resp.StatusCode == http.StatusNotFound) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not answer %s with %d", url, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
