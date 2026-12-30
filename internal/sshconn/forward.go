package sshconn

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"kero/internal/sshprofile"
)

// ForwardHandle manages a running SSH port-forwarding tunnel (-L, -R, or -D SOCKS5).
type ForwardHandle struct {
	Rule sshprofile.PortForward

	ln        net.Listener
	closeOnce sync.Once
	done      chan struct{}
	active    atomic.Int64
	bytesIn   atomic.Int64
	bytesOut  atomic.Int64
}

// StartForward starts a Local (-L), Remote (-R), or Dynamic SOCKS5 (-D) port
// forward over an established *ssh.Client.
func StartForward(client *ssh.Client, rule sshprofile.PortForward) (*ForwardHandle, error) {
	if client == nil {
		return nil, errors.New("SSH client is nil")
	}
	rule.Normalize()
	if err := sshprofile.ValidateForward(rule); err != nil {
		return nil, err
	}

	var (
		ln  net.Listener
		err error
	)
	switch rule.Kind {
	case sshprofile.ForwardLocal, sshprofile.ForwardDynamic:
		bind := net.JoinHostPort(rule.BindAddr, strconv.Itoa(rule.LocalPort))
		ln, err = net.Listen("tcp", bind)
		if err != nil {
			return nil, fmt.Errorf("listen %s: %w", bind, err)
		}
	case sshprofile.ForwardRemote:
		bind := net.JoinHostPort(rule.BindAddr, strconv.Itoa(rule.RemotePort))
		ln, err = client.Listen("tcp", bind)
		if err != nil {
			return nil, fmt.Errorf("remote listen %s: %w", bind, err)
		}
	default:
		return nil, fmt.Errorf("unsupported forward kind %q", rule.Kind)
	}

	h := &ForwardHandle{
		Rule: rule,
		ln:   ln,
		done: make(chan struct{}),
	}
	go h.serve(client)
	return h, nil
}

// Addr returns the actual bound listener address (useful when LocalPort is ephemeral in tests).
func (h *ForwardHandle) Addr() string {
	if h.ln == nil {
		return ""
	}
	return h.ln.Addr().String()
}

func (h *ForwardHandle) ActiveConns() int64 { return h.active.Load() }
func (h *ForwardHandle) BytesIn() int64     { return h.bytesIn.Load() }
func (h *ForwardHandle) BytesOut() int64    { return h.bytesOut.Load() }
func (h *ForwardHandle) Done() <-chan struct{} {
	return h.done
}

// Close stops accepting new connections and closes the tunnel listener.
func (h *ForwardHandle) Close() error {
	var err error
	h.closeOnce.Do(func() {
		if h.ln != nil {
			err = h.ln.Close()
		}
	})
	return err
}

func (h *ForwardHandle) serve(client *ssh.Client) {
	defer close(h.done)
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.active.Add(1)
		go func(c net.Conn) {
			defer func() {
				_ = c.Close()
				h.active.Add(-1)
			}()
			switch h.Rule.Kind {
			case sshprofile.ForwardLocal:
				h.handleLocal(client, c)
			case sshprofile.ForwardRemote:
				h.handleRemote(c)
			case sshprofile.ForwardDynamic:
				h.handleSOCKS5(client, c)
			}
		}(conn)
	}
}

func (h *ForwardHandle) handleLocal(client *ssh.Client, localConn net.Conn) {
	target := net.JoinHostPort(h.Rule.RemoteHost, strconv.Itoa(h.Rule.RemotePort))
	remoteConn, err := client.Dial("tcp", target)
	if err != nil {
		return
	}
	defer remoteConn.Close()
	h.pipeBoth(localConn, remoteConn)
}

func (h *ForwardHandle) handleRemote(remoteConn net.Conn) {
	target := net.JoinHostPort(h.Rule.RemoteHost, strconv.Itoa(h.Rule.LocalPort))
	localConn, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		return
	}
	defer localConn.Close()
	h.pipeBoth(localConn, remoteConn)
}

// handleSOCKS5 implements RFC 1928 SOCKS5 CONNECT (no-auth) over SSH.
func (h *ForwardHandle) handleSOCKS5(client *ssh.Client, conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	hasNoAuth := false
	for _, m := range methods {
		if m == 0x00 {
			hasNoAuth = true
			break
		}
	}
	if !hasNoAuth {
		_, _ = conn.Write([]byte{0x05, 0xFF})
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var req [4]byte
	if _, err := io.ReadFull(conn, req[:]); err != nil {
		return
	}
	if req[0] != 0x05 || req[1] != 0x01 { // only CONNECT supported
		writeSOCKS5Reply(conn, 0x07)
		return
	}

	var host string
	switch req[3] {
	case 0x01: // IPv4
		var ip [4]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	case 0x03: // Domain name
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return
		}
		dom := make([]byte, n[0])
		if _, err := io.ReadFull(conn, dom); err != nil {
			return
		}
		host = string(dom)
	case 0x04: // IPv6
		var ip [16]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	default:
		writeSOCKS5Reply(conn, 0x08)
		return
	}

	var portBuf [2]byte
	if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(portBuf[:]))
	target := net.JoinHostPort(host, strconv.Itoa(port))

	remoteConn, err := client.Dial("tcp", target)
	if err != nil {
		writeSOCKS5Reply(conn, 0x05)
		return
	}
	defer remoteConn.Close()

	_ = conn.SetDeadline(time.Time{})
	if !writeSOCKS5Reply(conn, 0x00) {
		return
	}
	h.pipeBoth(conn, remoteConn)
}

func writeSOCKS5Reply(conn net.Conn, rep byte) bool {
	_, err := conn.Write([]byte{0x05, rep, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err == nil
}

func (h *ForwardHandle) pipeBoth(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(b, a)
		h.bytesOut.Add(n)
		if cw, ok := b.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(a, b)
		h.bytesIn.Add(n)
		if cw, ok := a.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	wg.Wait()
}
