package sshprofile

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// GenerateEd25519Key creates a new Ed25519 SSH keypair formatted as an OpenSSH
// private key PEM block and an authorized_keys public key string.
func GenerateEd25519Key(comment string) (privatePEM, publicKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generating Ed25519 key: %w", err)
	}
	comment = strings.TrimSpace(comment)
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", fmt.Errorf("marshaling OpenSSH private key: %w", err)
	}
	privBytes := pem.EncodeToMemory(block)
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", fmt.Errorf("encoding SSH public key: %w", err)
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	if comment != "" {
		pubLine += " " + comment
	}
	return string(privBytes), pubLine, nil
}

// DerivePublicKey parses an OpenSSH/PEM private key (optionally encrypted with
// passphrase) and returns its authorized_keys public key line.
func DerivePublicKey(privatePEM, passphrase string) (string, error) {
	raw := []byte(strings.TrimSpace(privatePEM))
	if len(raw) == 0 {
		return "", errors.New("private key is empty")
	}
	var (
		signer ssh.Signer
		err    error
	)
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(raw)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}
