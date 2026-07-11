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
