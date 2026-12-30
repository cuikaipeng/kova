package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"kero/internal/secret"
	"kero/internal/sshprofile"
)

const (
	defaultDialTimeout      = 15 * time.Second
	defaultHandshakeTimeout = 30 * time.Second
)

// DialOptions configures dialing an SSH profile (including any jump hosts).
type DialOptions struct {
	ProfileID      string
	Profiles       []sshprofile.Profile
	Identities     []sshprofile.Identity
	Secrets        secret.Store
	KnownHostsPath string
	TrustHostKeys  []string
	Timeout        time.Duration
	OnStatus       func(string)
}

// Conn owns an active SSH client connection, any underlying jump-host
// connections, keepalive probing, and a lazily-created multiplexed SFTP client.
type Conn struct {
	Target    sshprofile.Profile
	JumpNames []string

	clients       []*ssh.Client
	closers       []io.Closer
	keepAliveStop chan struct{}
	closed        chan struct{}
	closeOnce     sync.Once

	sftpMu     sync.Mutex
	sftpClient *sftp.Client
}

// Dial connects to opts.ProfileID through its full jump-host chain.
func Dial(ctx context.Context, opts DialOptions) (*Conn, error) {
	chain, err := sshprofile.ResolveJumpChain(opts.ProfileID, opts.Profiles)
	if err != nil {
		return nil, err
	}
	if opts.Secrets == nil {
		opts.Secrets = secret.Default()
	}
	dialTimeout := opts.Timeout
	hsTimeout := opts.Timeout
	if dialTimeout <= 0 {
		dialTimeout = defaultDialTimeout
		hsTimeout = defaultHandshakeTimeout
	}
	status := func(msg string) {
		if opts.OnStatus != nil {
			opts.OnStatus(msg)
		}
	}

	var (
		clients   []*ssh.Client
		closers   []io.Closer
		jumpNames []string
	)
	cleanup := func() {
		for i := len(clients) - 1; i >= 0; i-- {
			_ = clients[i].Close()
		}
		for i := len(closers) - 1; i >= 0; i-- {
			_ = closers[i].Close()
		}
	}

	for i, hop := range chain {
		addr := hop.Addr()
		if len(chain) == 1 {
			status(fmt.Sprintf("Connecting to %s (%s)...", hop.EffectiveName(), hop.DisplayTarget()))
		} else if i == 0 {
			status(fmt.Sprintf("Connecting to jump host %s (%d/%d)...", hop.EffectiveName(), i+1, len(chain)))
		} else if i < len(chain)-1 {
			status(fmt.Sprintf("Jumping through %s to %s (%d/%d)...", chain[i-1].EffectiveName(), hop.EffectiveName(), i+1, len(chain)))
		} else {
			status(fmt.Sprintf("Jumping through %s to %s (%d/%d)...", chain[i-1].EffectiveName(), hop.EffectiveName(), i+1, len(chain)))
		}

		methods, authClosers, effUser, err := buildAuthMethods(hop, opts.Identities, opts.Secrets)
		closers = append(closers, authClosers...)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("%s: %w", hop.EffectiveName(), err)
		}
		if len(methods) == 0 {
			cleanup()
			return nil, fmt.Errorf("%s: no authentication method available", hop.EffectiveName())
		}

		cfg := &ssh.ClientConfig{
			User:            effUser,
			Auth:            methods,
			HostKeyCallback: HostKeyCallback(opts.KnownHostsPath, hop.EffectiveName(), hop.InsecureHost, opts.TrustHostKeys),
			Timeout:         hsTimeout,
		}
		if !hop.InsecureHost {
			cfg.HostKeyAlgorithms = HostKeyAlgorithms(opts.KnownHostsPath, addr)
		}

		var netConn net.Conn
		if i == 0 {
			dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
			netConn, err = dialer.DialContext(ctx, "tcp", addr)
		} else {
			netConn, err = dialThroughClient(ctx, clients[i-1], addr, dialTimeout)
		}
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("connecting to %s (%s): %w", hop.EffectiveName(), addr, err)
		}

		cl, err := handshakeSSH(ctx, netConn, addr, cfg, hsTimeout)
		if err != nil {
			_ = netConn.Close()
			cleanup()
			// Preserve typed host-key errors directly so callers can inspect them.
			var unk *HostKeyUnknownError
			var chg *HostKeyChangedError
			if errors.As(err, &unk) || errors.As(err, &chg) {
				return nil, err
			}
			return nil, fmt.Errorf("%s (%s): %w", hop.EffectiveName(), addr, err)
		}

		clients = append(clients, cl)
		if i < len(chain)-1 {
			jumpNames = append(jumpNames, hop.EffectiveName())
		}
	}

	target := chain[len(chain)-1]
	c := &Conn{
		Target:        target,
		JumpNames:     jumpNames,
		clients:       clients,
		closers:       closers,
		keepAliveStop: make(chan struct{}),
		closed:        make(chan struct{}),
	}

	// Monitor target client lifecycle and keepalive.
	go func() {
		_ = c.Client().Wait()
		_ = c.Close()
	}()
	if interval := target.EffectiveKeepAlive(); interval > 0 {
		go c.keepAliveLoop(time.Duration(interval) * time.Second)
	}
	return c, nil
}

// Test verifies connectivity, jump chain, host key, and authentication, then
// immediately closes the connection and returns elapsed RTT.
func Test(ctx context.Context, opts DialOptions) (time.Duration, error) {
	start := time.Now()
	c, err := Dial(ctx, opts)
	if err != nil {
		return 0, err
	}
	_ = c.Close()
	return time.Since(start), nil
}

// Client returns the target *ssh.Client.
func (c *Conn) Client() *ssh.Client {
	if len(c.clients) == 0 {
		return nil
	}
	return c.clients[len(c.clients)-1]
}

// Closed returns a channel that closes when the target SSH connection ends.
func (c *Conn) Closed() <-chan struct{} { return c.closed }

// ForwardAgent sets up SSH agent forwarding on sess if enabled by the profile.
func (c *Conn) ForwardAgent(sess *ssh.Session) error {
	if !c.Target.ForwardAgent {
		return nil
	}
	ag, closer, err := dialAgent()
	if err != nil {
		return err
	}
	if err := agent.ForwardToAgent(c.Client(), ag); err != nil {
		_ = closer.Close()
		return err
	}
	if err := agent.RequestAgentForwarding(sess); err != nil {
		_ = closer.Close()
		return err
	}
	c.sftpMu.Lock()
	c.closers = append(c.closers, closer)
	c.sftpMu.Unlock()
	return nil
}

// SFTP returns a lazily-initialized *sftp.Client sharing the target SSH
// connection.
func (c *Conn) SFTP() (*sftp.Client, error) {
	c.sftpMu.Lock()
	defer c.sftpMu.Unlock()
	select {
	case <-c.closed:
		return nil, errors.New("SSH connection is closed")
	default:
	}
	if c.sftpClient != nil {
		return c.sftpClient, nil
	}
	sc, err := sftp.NewClient(c.Client())
	if err != nil {
		return nil, fmt.Errorf("opening SFTP subsystem: %w", err)
	}
	c.sftpClient = sc
	return sc, nil
}

// ResetSFTP drops a broken SFTP subsystem handle so the next SFTP() call can
// reopen it on the live SSH connection.
func (c *Conn) ResetSFTP() {
	c.sftpMu.Lock()
	sc := c.sftpClient
	c.sftpClient = nil
	c.sftpMu.Unlock()
	if sc != nil {
		_ = sc.Close()
	}
}

// Close shuts down keepalive, SFTP, target SSH client, jump-host clients, and
// any open agent connections.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.keepAliveStop)
		close(c.closed)
		c.sftpMu.Lock()
		sc := c.sftpClient
		c.sftpClient = nil
		closers := c.closers
		c.closers = nil
		c.sftpMu.Unlock()
		if sc != nil {
			_ = sc.Close()
		}
		for i := len(c.clients) - 1; i >= 0; i-- {
			_ = c.clients[i].Close()
		}
		for i := len(closers) - 1; i >= 0; i-- {
			_ = closers[i].Close()
		}
	})
	return nil
}

func (c *Conn) keepAliveLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case <-c.keepAliveStop:
			return
		case <-ticker.C:
			done := make(chan error, 1)
			go func() {
				_, _, err := c.Client().SendRequest("keepalive@openssh.com", true, nil)
				done <- err
			}()
			select {
			case <-c.keepAliveStop:
				return
			case err := <-done:
				if err != nil {
					missed++
				} else {
					missed = 0
				}
			case <-time.After(interval):
				missed++
			}
			if missed >= 3 {
				_ = c.Close()
				return
			}
		}
	}
}

func dialThroughClient(ctx context.Context, jump *ssh.Client, addr string, timeout time.Duration) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type res struct {
		conn net.Conn
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		conn, err := jump.Dial("tcp", addr)
		ch <- res{conn, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-dialCtx.Done():
		go func() {
			if r := <-ch; r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, dialCtx.Err()
	}
}

func handshakeSSH(ctx context.Context, conn net.Conn, addr string, cfg *ssh.ClientConfig, timeout time.Duration) (*ssh.Client, error) {
	hsCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if dl, ok := hsCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
		defer func() { _ = conn.SetDeadline(time.Time{}) }()
	}
	stop := context.AfterFunc(hsCtx, func() {
		_ = conn.Close()
	})
	defer stop()

	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		if hsCtx.Err() != nil {
			return nil, hsCtx.Err()
		}
		return nil, err
	}
	return ssh.NewClient(cc, chans, reqs), nil
}

func buildAuthMethods(p sshprofile.Profile, identities []sshprofile.Identity, store secret.Store) ([]ssh.AuthMethod, []io.Closer, string, error) {
	var methods []ssh.AuthMethod
	var signers []ssh.Signer
	var closers []io.Closer
	seenPub := map[string]bool{}
	effUser := p.EffectiveUser()

	var ident *sshprofile.Identity
	if p.IdentityID != "" {
		ident = sshprofile.FindIdentity(identities, p.IdentityID)
		if ident != nil && strings.TrimSpace(p.User) == "" && strings.TrimSpace(ident.User) != "" {
			effUser = strings.TrimSpace(ident.User)
		}
	}

	appendSigner := func(s ssh.Signer) {
		if s == nil || s.PublicKey() == nil {
			return
		}
		k := string(s.PublicKey().Marshal())
		if seenPub[k] {
			return
		}
		seenPub[k] = true
		signers = append(signers, s)
	}

	// golang.org/x/crypto/ssh marks each AuthMethod name ("publickey") as tried
	// after the first attempt and skips any subsequent AuthMethod with the same
	// name. All public-key signers (explicit key files, identity keys, default
	// ~/.ssh keys, and SSH agent keys) MUST therefore be merged into a single
	// ssh.PublicKeys call.
	addAgent := func(required bool) error {
		ag, closer, err := dialAgent()
		if err != nil {
			if required {
				return fmt.Errorf("SSH agent: %w", err)
			}
			return nil
		}
		agSigners, err := ag.Signers()
		if err != nil {
			_ = closer.Close()
			if required {
				return fmt.Errorf("SSH agent: %w", err)
			}
			return nil
		}
		if len(agSigners) == 0 {
			_ = closer.Close()
			if required {
				return errors.New("SSH agent has no identities loaded")
			}
			return nil
		}
		closers = append(closers, closer)
		for _, s := range agSigners {
			appendSigner(s)
		}
		return nil
	}

	addKey := func(path string, passKey string, required bool) error {
		signer, err := loadPrivateKeyWithKey(path, passKey, store)
		if err != nil {
			if required {
				return err
			}
			return nil
		}
		appendSigner(signer)
		return nil
	}

	addInlineKey := func(identID string, required bool) error {
		pemStr, err := store.Get(secret.IdentityPrivateKeyKey(identID))
		if err != nil {
			if errors.Is(err, secret.ErrNotFound) {
				if required {
					return errors.New("no private key stored in identity")
				}
				return nil
			}
			return err
		}
		signer, err := parsePrivateKeyWithSecret([]byte(pemStr), "identity "+identID, secret.IdentityPassphraseKey(identID), store)
		if err != nil {
			if required {
				return err
			}
			return nil
		}
		appendSigner(signer)
		return nil
	}

	addPasswordKey := func(pwKey string, required bool) error {
		pw, err := store.Get(pwKey)
		if err != nil {
			if errors.Is(err, secret.ErrNotFound) {
				if required {
					return errors.New("no saved password in keychain")
				}
				return nil
			}
			return err
		}
		methods = append(methods, ssh.Password(pw), passwordKeyboardInteractive(pw))
		return nil
	}

	// If a reusable Identity is bound to the profile, use its credentials first.
	if ident != nil {
		switch ident.Kind {
		case sshprofile.IdentityPassword:
			if err := addPasswordKey(secret.IdentityPasswordKey(ident.ID), true); err != nil {
				return nil, closers, effUser, err
			}
		case sshprofile.IdentityKey:
			loaded := false
			if ident.HasInlineKey {
				if err := addInlineKey(ident.ID, true); err != nil {
					return nil, closers, effUser, err
				}
				loaded = true
			}
			if ident.KeyPath != "" {
				if err := addKey(ident.KeyPath, secret.IdentityPassphraseKey(ident.ID), !loaded); err != nil {
					return nil, closers, effUser, err
				}
				loaded = true
			}
			if !loaded {
				return nil, closers, effUser, fmt.Errorf("identity %q has no private key", ident.Name)
			}
		}
		if len(signers) > 0 {
			methods = append([]ssh.AuthMethod{ssh.PublicKeys(signers...)}, methods...)
		}
		return methods, closers, effUser, nil
	}

	switch p.Auth {
	case sshprofile.AuthPassword:
		if err := addPasswordKey(secret.PasswordKey(p.ID), true); err != nil {
			return nil, closers, effUser, err
		}
	case sshprofile.AuthKey:
		if p.KeyPath != "" {
			if err := addKey(p.KeyPath, secret.PassphraseKey(p.ID), true); err != nil {
				return nil, closers, effUser, err
			}
		} else {
			for _, def := range defaultKeyPaths() {
				_ = addKey(def, secret.PassphraseKey(p.ID), false)
			}
			if len(signers) == 0 {
				return nil, closers, effUser, errors.New("no private key configured or found in ~/.ssh")
			}
		}
	case sshprofile.AuthAgent:
		if err := addAgent(true); err != nil {
			return nil, closers, effUser, err
		}
	default: // AuthAuto
		if p.KeyPath != "" {
			if err := addKey(p.KeyPath, secret.PassphraseKey(p.ID), true); err != nil {
				return nil, closers, effUser, err
			}
		} else {
			for _, def := range defaultKeyPaths() {
				_ = addKey(def, secret.PassphraseKey(p.ID), false)
			}
		}
		_ = addAgent(false)
		if err := addPasswordKey(secret.PasswordKey(p.ID), false); err != nil {
			return nil, closers, effUser, err
		}
	}

	if len(signers) > 0 {
		methods = append([]ssh.AuthMethod{ssh.PublicKeys(signers...)}, methods...)
	}
	return methods, closers, effUser, nil
}

// passwordKeyboardInteractive answers standard PAM password challenges (both
// English and Chinese prompts such as EulerOS / bastion servers) once per
// connection attempt so servers with PasswordAuthentication=no still support
// saved-password auto-login.
func passwordKeyboardInteractive(password string) ssh.AuthMethod {
	attempts := 0
	return ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
		if len(questions) == 0 {
			return nil, nil
		}
		if attempts >= 2 {
			return nil, errors.New("keyboard-interactive password rejected")
		}
		attempts++
		answers := make([]string, len(questions))
		for i, q := range questions {
			low := strings.ToLower(q)
			isPassPrompt := strings.Contains(low, "password") ||
				strings.Contains(low, "passcode") ||
				strings.Contains(low, "passphrase") ||
				strings.Contains(q, "密码") ||
				strings.Contains(q, "口令")
			if i < len(echos) && !echos[i] && (isPassPrompt || len(questions) == 1) {
				answers[i] = password
			}
		}
		return answers, nil
	})
}

func loadPrivateKeyWithKey(keyPath, passphraseKey string, store secret.Store) (ssh.Signer, error) {
	full := expandHomePath(keyPath)
	raw, err := os.ReadFile(full)
	if err != nil {
		return nil, fmt.Errorf("reading key %s: %w", keyPath, err)
	}
	return parsePrivateKeyWithSecret(raw, keyPath, passphraseKey, store)
}

func parsePrivateKeyWithSecret(raw []byte, label, passphraseKey string, store secret.Store) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(raw)
	if err == nil {
		return signer, nil
	}
	var passErr *ssh.PassphraseMissingError
	if errors.As(err, &passErr) {
		pass, serr := store.Get(passphraseKey)
		if serr != nil {
			return nil, fmt.Errorf("key %s requires a passphrase (save it in settings)", label)
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(pass))
		if err != nil {
			return nil, fmt.Errorf("decrypting key %s: %w", label, err)
		}
		return signer, nil
	}
	return nil, fmt.Errorf("parsing key %s: %w", label, err)
}

func defaultKeyPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".ssh", "id_ed25519"),
		filepath.Join(home, ".ssh", "id_ecdsa"),
		filepath.Join(home, ".ssh", "id_rsa"),
	}
}

func expandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}
