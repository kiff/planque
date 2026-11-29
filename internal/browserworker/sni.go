package browserworker

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"time"
)

// errHelloRead ends the handshake once the ClientHello is read: nothing is
// answered to the client.
var errHelloRead = errors.New("hello read")

// serverName reads the client's TLS ClientHello from c and returns the
// server name it asks for, with every byte read, to send on as they came.
// A connection that isn't TLS, or names no server, is an error.
func serverName(c net.Conn) (string, []byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(15 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	var read bytes.Buffer
	var name string
	conn := &helloConn{r: io.TeeReader(io.LimitReader(c, 64<<10), &read)}
	err := tls.Server(conn, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		name = h.ServerName
		return nil, errHelloRead
	}}).Handshake()
	if !errors.Is(err, errHelloRead) || name == "" {
		return "", nil, errors.New("no TLS server name")
	}
	return name, read.Bytes(), nil
}

// helloConn reads from r and writes nowhere: the handshake that reads the
// ClientHello answers nothing.
type helloConn struct {
	net.Conn
	r io.Reader
}

func (h *helloConn) Read(b []byte) (int, error)       { return h.r.Read(b) }
func (h *helloConn) Write(b []byte) (int, error)      { return len(b), nil }
func (h *helloConn) Close() error                     { return nil }
func (h *helloConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (h *helloConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (h *helloConn) SetDeadline(time.Time) error      { return nil }
func (h *helloConn) SetReadDeadline(time.Time) error  { return nil }
func (h *helloConn) SetWriteDeadline(time.Time) error { return nil }
