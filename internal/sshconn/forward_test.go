package sshconn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"kero/internal/secret"
	"kero/internal/sshprofile"
)

func startForwardTestSSHServer(t *testing.T, allowKey ssh.PublicKey, allowKBIPass string) (string, int, func()) {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			if allowKey != nil && bytes.Equal(pub.Marshal(), allowKey.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, ssh.ErrNoAuth
		},
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			if allowKBIPass == "" {
				return nil, ssh.ErrNoAuth
			}
			ans, err := client(c.User(), "登录认证", []string{"请输入密码: "}, []bool{false})
			if err != nil || len(ans) != 1 || ans[0] != allowKBIPass {
				return nil, ssh.ErrNoAuth
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer sc.Close()

				// Handle tcpip-forward requests for -R testing.
				go func() {
					for req := range reqs {
						if req.Type == "tcpip-forward" {
							var p struct {
								Addr string
								Port uint32
							}
							if err := ssh.Unmarshal(req.Payload, &p); err != nil {
								_ = req.Reply(false, nil)
								continue
							}
							rln, err := net.Listen("tcp", net.JoinHostPort(p.Addr, strconv.Itoa(int(p.Port))))
							if err != nil {
								_ = req.Reply(false, nil)
								continue
							}
							tcpAddr := rln.Addr().(*net.TCPAddr)
							_ = req.Reply(true, ssh.Marshal(struct{ Port uint32 }{uint32(tcpAddr.Port)}))
							go func() {
								_ = sc.Wait()
								_ = rln.Close()
							}()
							go func() {
								for {
									rc, err := rln.Accept()
									if err != nil {
										return
									}
									go func(rc net.Conn) {
										defer rc.Close()
										ra := rc.RemoteAddr().(*net.TCPAddr)
										payload := ssh.Marshal(struct {
											DestAddr   string
											DestPort   uint32
											OriginAddr string
											OriginPort uint32
										}{p.Addr, uint32(tcpAddr.Port), ra.IP.String(), uint32(ra.Port)})
										ch, creqs, err := sc.OpenChannel("forwarded-tcpip", payload)
										if err != nil {
											return
										}
										go ssh.DiscardRequests(creqs)
										defer ch.Close()
										var pwg sync.WaitGroup
										pwg.Add(2)
										go func() { defer pwg.Done(); _, _ = io.Copy(ch, rc) }()
										go func() { defer pwg.Done(); _, _ = io.Copy(rc, ch) }()
										pwg.Wait()
									}(rc)
								}
							}()
							continue
						}
						if req.WantReply {
							_ = req.Reply(false, nil)
						}
					}
				}()

				for newCh := range chans {
					if newCh.ChannelType() == "direct-tcpip" {
						var d struct {
							DestAddr   string
							DestPort   uint32
							OriginAddr string
							OriginPort uint32
						}
						if err := ssh.Unmarshal(newCh.ExtraData(), &d); err != nil {
							_ = newCh.Reject(ssh.Prohibited, "bad payload")
							continue
						}
						dst, err := net.DialTimeout("tcp", net.JoinHostPort(d.DestAddr, strconv.Itoa(int(d.DestPort))), 5*time.Second)
						if err != nil {
							_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
							continue
						}
						ch, creqs, err := newCh.Accept()
						if err != nil {
							_ = dst.Close()
							continue
						}
						go ssh.DiscardRequests(creqs)
						go func() {
							defer ch.Close()
							defer dst.Close()
							var pwg sync.WaitGroup
							pwg.Add(2)
							go func() { defer pwg.Done(); _, _ = io.Copy(dst, ch); _ = dst.(*net.TCPConn).CloseWrite() }()
							go func() { defer pwg.Done(); _, _ = io.Copy(ch, dst); _ = ch.CloseWrite() }()
							pwg.Wait()
						}()
						continue
					}
					_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				}
			}(nc)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func startEchoTCP(t *testing.T) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, func() { _ = ln.Close() }
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestIdentityInlineKeyAndChineseKeyboardInteractive(t *testing.T) {
	privPEM, pubLine, err := sshprofile.GenerateEd25519Key("kova-test")
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubLine))
	if err != nil {
		t.Fatal(err)
	}
	host, port, stop := startForwardTestSSHServer(t, pub, "secret-cn-pw")
	defer stop()

	// 1. Reusable Identity with inline Ed25519 key stored in secret.Store.
	store := secret.NewMemoryStore()
	ident := sshprofile.Identity{
		ID:           "id-ed1",
		Name:         "Shared Key",
		Kind:         sshprofile.IdentityKey,
		User:         "alice",
		PublicKey:    pubLine,
		HasInlineKey: true,
	}
	_ = store.Set(secret.IdentityPrivateKeyKey(ident.ID), privPEM)
	prof := sshprofile.Profile{
		ID:           "p1",
		Name:         "Srv1",
		Host:         host,
		Port:         port,
		IdentityID:   ident.ID,
		InsecureHost: true,
	}
	conn, err := Dial(context.Background(), DialOptions{
		ProfileID:  prof.ID,
		Profiles:   []sshprofile.Profile{prof},
		Identities: []sshprofile.Identity{ident},
		Secrets:    store,
	})
	if err != nil {
		t.Fatalf("Dial with reusable inline key identity failed: %v", err)
	}
	_ = conn.Close()

	// 2. Chinese PAM keyboard-interactive password prompt ("请输入密码: ").
	prof2 := sshprofile.Profile{
		ID:           "p2",
		Name:         "EulerSrv",
		Host:         host,
		Port:         port,
		User:         "root",
		Auth:         sshprofile.AuthPassword,
		InsecureHost: true,
	}
	_ = store.Set(secret.PasswordKey(prof2.ID), "secret-cn-pw")
	conn2, err := Dial(context.Background(), DialOptions{
		ProfileID: prof2.ID,
		Profiles:  []sshprofile.Profile{prof2},
		Secrets:   store,
	})
	if err != nil {
		t.Fatalf("Dial with Chinese keyboard-interactive password prompt failed: %v", err)
	}
	_ = conn2.Close()
}

func TestPortForwardsLocalRemoteAndDynamicSOCKS5(t *testing.T) {
	privPEM, pubLine, err := sshprofile.GenerateEd25519Key("kova-fwd")
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pubLine))
	if err != nil {
		t.Fatal(err)
	}
	sshHost, sshPort, stopSSH := startForwardTestSSHServer(t, pub, "")
	defer stopSSH()

	echoHost, echoPort, stopEcho := startEchoTCP(t)
	defer stopEcho()

	store := secret.NewMemoryStore()
	ident := sshprofile.Identity{ID: "id-fwd", Name: "FwdKey", Kind: sshprofile.IdentityKey, User: "root", HasInlineKey: true}
	_ = store.Set(secret.IdentityPrivateKeyKey(ident.ID), privPEM)
	prof := sshprofile.Profile{ID: "p-fwd", Name: "FwdSrv", Host: sshHost, Port: sshPort, IdentityID: ident.ID, InsecureHost: true}
	conn, err := Dial(context.Background(), DialOptions{
		ProfileID:  prof.ID,
		Profiles:   []sshprofile.Profile{prof},
		Identities: []sshprofile.Identity{ident},
		Secrets:    store,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	// 1. Local forward (-L)
	localPort := freeTCPPort(t)
	lh, err := StartForward(conn.Client(), sshprofile.PortForward{
		ID:         "fwd-l",
		ProfileID:  prof.ID,
		Kind:       sshprofile.ForwardLocal,
		BindAddr:   "127.0.0.1",
		LocalPort:  localPort,
		RemoteHost: echoHost,
		RemotePort: echoPort,
	})
	if err != nil {
		t.Fatalf("StartForward local: %v", err)
	}
	defer lh.Close()
	assertEchoRoundTrip(t, lh.Addr(), "hello-local-forward")

	// 2. Remote forward (-R)
	remotePort := freeTCPPort(t)
	rh, err := StartForward(conn.Client(), sshprofile.PortForward{
		ID:         "fwd-r",
		ProfileID:  prof.ID,
		Kind:       sshprofile.ForwardRemote,
		BindAddr:   "127.0.0.1",
		LocalPort:  echoPort,
		RemoteHost: echoHost,
		RemotePort: remotePort,
	})
	if err != nil {
		t.Fatalf("StartForward remote: %v", err)
	}
	defer rh.Close()
	assertEchoRoundTrip(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(remotePort)), "hello-remote-forward")

	// 3. Dynamic SOCKS5 forward (-D)
	socksPort := freeTCPPort(t)
	dh, err := StartForward(conn.Client(), sshprofile.PortForward{
		ID:        "fwd-d",
		ProfileID: prof.ID,
		Kind:      sshprofile.ForwardDynamic,
		BindAddr:  "127.0.0.1",
		LocalPort: socksPort,
	})
	if err != nil {
		t.Fatalf("StartForward dynamic: %v", err)
	}
	defer dh.Close()

	sc, err := net.DialTimeout("tcp", dh.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial socks5: %v", err)
	}
	defer sc.Close()
	// Greeting: SOCKS5, 1 method (no-auth)
	if _, err := sc.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	var greet [2]byte
	if _, err := io.ReadFull(sc, greet[:]); err != nil || greet != [2]byte{0x05, 0x00} {
		t.Fatalf("bad socks5 greeting reply: %v %x", err, greet)
	}
	// CONNECT to domain "localhost":echoPort
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len("localhost"))}
	req = append(req, []byte("localhost")...)
	var pbuf [2]byte
	binary.BigEndian.PutUint16(pbuf[:], uint16(echoPort))
	req = append(req, pbuf[:]...)
	if _, err := sc.Write(req); err != nil {
		t.Fatal(err)
	}
	var rep [10]byte
	if _, err := io.ReadFull(sc, rep[:]); err != nil || rep[1] != 0x00 {
		t.Fatalf("socks5 connect failed: %v %x", err, rep)
	}
	msg := []byte("hello-socks5-proxy")
	if _, err := sc.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(sc, got); err != nil || string(got) != string(msg) {
		t.Fatalf("socks5 echo = %q (%v), want %q", got, err, msg)
	}
}

func assertEchoRoundTrip(t *testing.T, addr, payload string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read from %s: %v", addr, err)
	}
	if string(got) != payload {
		t.Fatalf("echo from %s = %q, want %q", addr, got, payload)
	}
}
