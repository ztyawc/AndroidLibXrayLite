package libv2ray

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewDelayTestTransportAllowsKeepAlives(t *testing.T) {
	tr := newDelayTestTransport(nil)
	if tr.DisableKeepAlives {
		t.Fatal("delay test transport must reuse healthy CONNECT tunnels")
	}
	if tr.TLSHandshakeTimeout != delayTLSHandshakeLimit {
		t.Fatalf("unexpected TLS handshake limit: %v", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout != delayResponseLimit {
		t.Fatalf("unexpected response header limit: %v", tr.ResponseHeaderTimeout)
	}
}

type closedPipeWriteConn struct {
	net.Conn
}

func (c *closedPipeWriteConn) Write(b []byte) (int, error) {
	return len(b), io.ErrClosedPipe
}

func TestDelayTestConnReportsNoBytesForClosedPipe(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	conn := &delayTestConn{Conn: &closedPipeWriteConn{Conn: client}}
	n, err := conn.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	if err != io.ErrClosedPipe {
		t.Fatalf("unexpected write error: %v", err)
	}
	if n != 0 {
		t.Fatalf("closed pipe must report zero written bytes: got %d", n)
	}
}

type callbackRecorder struct {
	events []string
}

func (c *callbackRecorder) Startup() int {
	return 0
}

func (c *callbackRecorder) Shutdown() int {
	c.events = append(c.events, "shutdown")
	return 0
}

func (c *callbackRecorder) OnEmitStatus(_ int, _ string) int {
	c.events = append(c.events, "status")
	return 0
}

func TestStopLoopSignalsShutdownBeforeStatusAndCancelsDelayContext(t *testing.T) {
	callback := &callbackRecorder{}
	controller := &CoreController{
		CallbackHandler: callback,
		IsRunning:       true,
	}
	ctx, release := controller.newDelayContext(5 * time.Second)
	defer release()

	if err := controller.StopLoop(); err != nil {
		t.Fatalf("StopLoop returned an error: %v", err)
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("StopLoop must cancel in-flight delay contexts: got %v", ctx.Err())
	}
	if controller.IsRunning {
		t.Fatal("StopLoop must mark the controller as stopped")
	}
	if len(callback.events) != 2 || callback.events[0] != "shutdown" || callback.events[1] != "status" {
		t.Fatalf("unexpected callback sequence: %#v", callback.events)
	}
}

func TestMeasureDelayWithClientDoesNotRepeatTimedOutAttempt(t *testing.T) {
	var hits atomic.Int32
	unblock := make(chan struct{})
	defer close(unblock)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-r.Context().Done():
		case <-unblock:
		}
	}))
	defer server.Close()

	client := &http.Client{Timeout: 60 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	delay, err := measureDelayWithClient(ctx, client, server.URL)
	if delay != -1 || err == nil {
		t.Fatalf("expected timeout failure, got delay=%d err=%v", delay, err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("timed-out probe must not run a second attempt: got %d requests", got)
	}
}

func TestCancelMeasureDelayUnblocksInFlightProbePromptly(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()

	controller := &CoreController{}
	ctx, release := controller.newDelayContext(5 * time.Second)
	defer release()

	done := make(chan error, 1)
	go func() {
		_, err := measureDelayWithClient(ctx, server.Client(), server.URL)
		done <- err
	}()

	<-entered
	controller.CancelMeasureDelay()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("CancelMeasureDelay did not unblock in-flight probe within 1s")
	}
}
