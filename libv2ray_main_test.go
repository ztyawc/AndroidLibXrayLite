package libv2ray

import (
	"io"
	"net"
	"testing"
)

func TestNewDelayTestTransportAllowsKeepAlives(t *testing.T) {
	if newDelayTestTransport(nil).DisableKeepAlives {
		t.Fatal("delay test transport must reuse healthy CONNECT tunnels")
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

func TestStopLoopSignalsShutdownBeforeStatus(t *testing.T) {
	callback := &callbackRecorder{}
	controller := &CoreController{
		CallbackHandler: callback,
		IsRunning:       true,
	}

	if err := controller.StopLoop(); err != nil {
		t.Fatalf("StopLoop returned an error: %v", err)
	}
	if controller.IsRunning {
		t.Fatal("StopLoop must mark the controller as stopped")
	}
	if len(callback.events) != 2 || callback.events[0] != "shutdown" || callback.events[1] != "status" {
		t.Fatalf("unexpected callback sequence: %#v", callback.events)
	}
}
