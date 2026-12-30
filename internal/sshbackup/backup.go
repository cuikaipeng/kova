// Package sshbackup exports and imports Kova SSH servers, identities, snippets,
// port forwards, and (when encrypted) OS keychain secrets as portable
// cross-platform .kovabackup.json files sealed with Argon2id + AES-256-GCM.
package sshbackup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"

	"kero/internal/secret"
	"kero/internal/sshprofile"
)

const (
	FormatV1 = "kova.backup.v1"

	defaultArgonTime    = 3
	defaultArgonMemKB   = 64 * 1024
	defaultArgonThreads = 4
)

var (
	ErrWrongPassphrase = errors.New("incorrect backup passphrase or corrupted backup")
	ErrPassphraseNeed  = errors.New("a passphrase is required to encrypt secrets")
	ErrUnsupportedFmt  = errors.New("unsupported Kova backup format")
)

// KDFParams stores Argon2id parameters inside encrypted envelopes so future
// tuning remains backwards-compatible.
type KDFParams struct {
	Time     uint32 `json:"time"`
	MemoryKB uint32 `json:"memoryKB"`
	Threads  uint8  `json:"threads"`
}

// Envelope is the outer JSON structure written to a .kovabackup.json file.
type Envelope struct {
	Format     string     `json:"format"`
	Encrypted  bool       `json:"encrypted"`
	CreatedAt  string     `json:"createdAt"`
	KDF        string     `json:"kdf,omitempty"`
	KDFParams  *KDFParams `json:"kdfParams,omitempty"`
	Salt       string     `json:"salt,omitempty"`
	Nonce      string     `json:"nonce,omitempty"`
	Ciphertext string     `json:"ciphertext,omitempty"`
	Payload    *Payload   `json:"payload,omitempty"`
}

// EnvelopeInfo describes a backup file before decryption.
type EnvelopeInfo struct {
	Format    string
	Encrypted bool
	CreatedAt string
}

// Payload holds the unencrypted backup contents.
type Payload struct {
	Profiles     []sshprofile.Profile     `json:"profiles,omitempty"`
	Identities   []sshprofile.Identity    `json:"identities,omitempty"`
	Snippets     []sshprofile.Snippet     `json:"snippets,omitempty"`
	PortForwards []sshprofile.PortForward `json:"portForwards,omitempty"`
	Secrets      map[string]string        `json:"secrets,omitempty"`
}

// Categories selects which backup sections to export or import.
type Categories struct {
	Profiles   bool
	Identities bool
	Snippets   bool
	Forwards   bool
	Secrets    bool
}

// AllCategories returns Categories with every section enabled.
func AllCategories(includeSecrets bool) Categories {
	return Categories{
		Profiles:   true,
		Identities: true,
		Snippets:   true,
		Forwards:   true,
		Secrets:    includeSecrets,
	}
}

// ExportOptions controls how a backup file is produced.
type ExportOptions struct {
	Passphrase string
	Categories Categories
}

// ImportMode controls whether incoming items merge with or replace existing ones.
type ImportMode string

const (
	ImportMerge   ImportMode = "merge"
	ImportReplace ImportMode = "replace"
)

// ImportOptions controls how a decrypted Payload is applied.
type ImportOptions struct {
	Mode       ImportMode
	Categories Categories
}

// ImportPreview summarizes what an import would change before applying it.
type ImportPreview struct {
	ProfilesAdded     int
	ProfilesUpdated   int
	IdentitiesAdded   int
	IdentitiesUpdated int
	SnippetsAdded     int
	SnippetsUpdated   int
	ForwardsAdded     int
	ForwardsUpdated   int
	SecretsIncluded   int
}

func (p ImportPreview) TotalItems() int {
	return p.ProfilesAdded + p.ProfilesUpdated +
		p.IdentitiesAdded + p.IdentitiesUpdated +
		p.SnippetsAdded + p.SnippetsUpdated +
		p.ForwardsAdded + p.ForwardsUpdated
}

// Export serializes selected SSH configuration categories (and keychain secrets
// when encrypted with a passphrase) into a .kovabackup.json byte slice.
func Export(cfg sshprofile.Config, store secret.Store, opts ExportOptions) ([]byte, error) {
	pass := opts.Passphrase
	if opts.Categories.Secrets && strings.TrimSpace(pass) == "" {
		return nil, ErrPassphraseNeed
	}

	var pay Payload
	if opts.Categories.Profiles {
		pay.Profiles = slices.Clone(cfg.Profiles)
	}
	if opts.Categories.Identities {
		pay.Identities = slices.Clone(cfg.Identities)
	}
	if opts.Categories.Snippets {
		pay.Snippets = slices.Clone(cfg.Snippets)
	}
	if opts.Categories.Forwards {
		pay.PortForwards = slices.Clone(cfg.PortForwards)
	}

	if opts.Categories.Secrets && store != nil {
		pay.Secrets = map[string]string{}
		if opts.Categories.Profiles {
			for _, p := range pay.Profiles {
				for _, k := range []string{secret.PasswordKey(p.ID), secret.PassphraseKey(p.ID)} {
					if v, err := store.Get(k); err == nil && v != "" {
						pay.Secrets[k] = v
					}
				}
			}
		}
		if opts.Categories.Identities {
			for _, id := range pay.Identities {
				for _, k := range []string{
					secret.IdentityPasswordKey(id.ID),
					secret.IdentityPassphraseKey(id.ID),
					secret.IdentityPrivateKeyKey(id.ID),
				} {
					if v, err := store.Get(k); err == nil && v != "" {
						pay.Secrets[k] = v
					}
				}
			}
		}
		if len(pay.Secrets) == 0 {
			pay.Secrets = nil
		}
	} else {
		// Plaintext exports never claim secrets are present.
		for i := range pay.Profiles {
			pay.Profiles[i].HasPassword = false
			pay.Profiles[i].HasPassphrase = false
		}
		for i := range pay.Identities {
			pay.Identities[i].HasPassword = false
			pay.Identities[i].HasPassphrase = false
			pay.Identities[i].HasInlineKey = false
		}
	}

	env := Envelope{
		Format:    FormatV1,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	if strings.TrimSpace(pass) == "" {
		env.Encrypted = false
		env.Payload = &pay
		return json.MarshalIndent(env, "", "  ")
	}

	plain, err := json.Marshal(pay)
	if err != nil {
		return nil, err
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, err
	}
	params := KDFParams{
		Time:     defaultArgonTime,
		MemoryKB: defaultArgonMemKB,
		Threads:  defaultArgonThreads,
	}
	key := argon2.IDKey([]byte(pass), salt[:], params.Time, params.MemoryKB, params.Threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, []byte(FormatV1))

	env.Encrypted = true
	env.KDF = "argon2id"
	env.KDFParams = &params
	env.Salt = base64.StdEncoding.EncodeToString(salt[:])
	env.Nonce = base64.StdEncoding.EncodeToString(nonce)
	env.Ciphertext = base64.StdEncoding.EncodeToString(ct)
	return json.MarshalIndent(env, "", "  ")
}

// Inspect parses the outer backup envelope without decrypting its contents.
func Inspect(raw []byte) (EnvelopeInfo, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return EnvelopeInfo{}, fmt.Errorf("invalid backup JSON: %w", err)
	}
	if env.Format != FormatV1 {
		return EnvelopeInfo{}, fmt.Errorf("%w: %q", ErrUnsupportedFmt, env.Format)
	}
	return EnvelopeInfo{
		Format:    env.Format,
		Encrypted: env.Encrypted,
		CreatedAt: env.CreatedAt,
	}, nil
}

// Open decodes (and decrypts, if encrypted) a backup file into a Payload.
func Open(raw []byte, passphrase string) (Payload, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Payload{}, fmt.Errorf("invalid backup JSON: %w", err)
	}
	if env.Format != FormatV1 {
		return Payload{}, fmt.Errorf("%w: %q", ErrUnsupportedFmt, env.Format)
	}
	if !env.Encrypted {
		if env.Payload == nil {
			return Payload{}, errors.New("backup payload is missing")
		}
		// Never trust plaintext secrets even if hand-edited into a plaintext file.
		p := *env.Payload
		p.Secrets = nil
		return p, nil
	}
	if env.KDF != "argon2id" || env.KDFParams == nil {
		return Payload{}, fmt.Errorf("unsupported KDF %q", env.KDF)
	}
	if env.KDFParams.Time == 0 || env.KDFParams.MemoryKB < 1024 || env.KDFParams.MemoryKB > 1024*1024 || env.KDFParams.Threads == 0 {
		return Payload{}, errors.New("invalid KDF parameters in backup")
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) < 8 {
		return Payload{}, errors.New("invalid backup salt")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return Payload{}, errors.New("invalid backup nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return Payload{}, errors.New("invalid backup ciphertext")
	}
	key := argon2.IDKey([]byte(passphrase), salt, env.KDFParams.Time, env.KDFParams.MemoryKB, env.KDFParams.Threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return Payload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Payload{}, err
	}
	if len(nonce) != gcm.NonceSize() {
		return Payload{}, errors.New("invalid backup nonce length")
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(FormatV1))
	if err != nil {
		return Payload{}, ErrWrongPassphrase
	}
	var pay Payload
	if err := json.Unmarshal(plain, &pay); err != nil {
		return Payload{}, fmt.Errorf("corrupt backup payload: %w", err)
	}
	return pay, nil
}

// Preview calculates what applying incoming onto current would add or update.
func Preview(current sshprofile.Config, incoming Payload, opts ImportOptions) ImportPreview {
	_, prev := mergeConfigs(current, incoming, opts)
	return prev
}

// Apply merges or replaces selected categories from incoming into current and
// writes imported secrets to store (when opts.Categories.Secrets is true).
func Apply(current sshprofile.Config, incoming Payload, opts ImportOptions, store secret.Store) (sshprofile.Config, ImportPreview, error) {
	next, prev := mergeConfigs(current, incoming, opts)
	if opts.Categories.Secrets && store != nil && len(incoming.Secrets) > 0 {
		allowedKeys := allowedSecretKeys(incoming, opts.Categories)
		for k, v := range incoming.Secrets {
			if !allowedKeys[k] || v == "" {
				continue
			}
			if err := store.Set(k, v); err != nil {
				return current, prev, fmt.Errorf("storing imported secret %s: %w", k, err)
			}
		}
	}
	return next, prev, nil
}

func allowedSecretKeys(pay Payload, cats Categories) map[string]bool {
	ok := map[string]bool{}
	if cats.Profiles {
		for _, p := range pay.Profiles {
			ok[secret.PasswordKey(p.ID)] = true
			ok[secret.PassphraseKey(p.ID)] = true
		}
	}
	if cats.Identities {
		for _, id := range pay.Identities {
			ok[secret.IdentityPasswordKey(id.ID)] = true
			ok[secret.IdentityPassphraseKey(id.ID)] = true
			ok[secret.IdentityPrivateKeyKey(id.ID)] = true
		}
	}
	return ok
}

func mergeConfigs(current sshprofile.Config, incoming Payload, opts ImportOptions) (sshprofile.Config, ImportPreview) {
	next := sshprofile.Config{
		Profiles:     slices.Clone(current.Profiles),
		Identities:   slices.Clone(current.Identities),
		Snippets:     slices.Clone(current.Snippets),
		PortForwards: slices.Clone(current.PortForwards),
	}
	var prev ImportPreview
	replace := opts.Mode == ImportReplace

	if opts.Categories.Profiles && len(incoming.Profiles) > 0 {
		if replace {
			next.Profiles = slices.Clone(incoming.Profiles)
			prev.ProfilesAdded = len(incoming.Profiles)
		} else {
			for _, in := range incoming.Profiles {
				in.Normalize()
				if idx := slices.IndexFunc(next.Profiles, func(o sshprofile.Profile) bool { return o.ID == in.ID }); idx >= 0 {
					next.Profiles[idx] = in
					prev.ProfilesUpdated++
				} else {
					next.Profiles = append(next.Profiles, in)
					prev.ProfilesAdded++
				}
			}
		}
	}
	if opts.Categories.Identities && len(incoming.Identities) > 0 {
		if replace {
			next.Identities = slices.Clone(incoming.Identities)
			prev.IdentitiesAdded = len(incoming.Identities)
		} else {
			for _, in := range incoming.Identities {
				in.Normalize()
				if idx := slices.IndexFunc(next.Identities, func(o sshprofile.Identity) bool { return o.ID == in.ID }); idx >= 0 {
					next.Identities[idx] = in
					prev.IdentitiesUpdated++
				} else {
					next.Identities = append(next.Identities, in)
					prev.IdentitiesAdded++
				}
			}
		}
	}
	if opts.Categories.Snippets && len(incoming.Snippets) > 0 {
		if replace {
			next.Snippets = slices.Clone(incoming.Snippets)
			prev.SnippetsAdded = len(incoming.Snippets)
		} else {
			for _, in := range incoming.Snippets {
				in.Normalize()
				if idx := slices.IndexFunc(next.Snippets, func(o sshprofile.Snippet) bool { return o.ID == in.ID }); idx >= 0 {
					next.Snippets[idx] = in
					prev.SnippetsUpdated++
				} else {
					next.Snippets = append(next.Snippets, in)
					prev.SnippetsAdded++
				}
			}
		}
	}
	if opts.Categories.Forwards && len(incoming.PortForwards) > 0 {
		if replace {
			next.PortForwards = slices.Clone(incoming.PortForwards)
			prev.ForwardsAdded = len(incoming.PortForwards)
		} else {
			for _, in := range incoming.PortForwards {
				in.Normalize()
				if idx := slices.IndexFunc(next.PortForwards, func(o sshprofile.PortForward) bool { return o.ID == in.ID }); idx >= 0 {
					next.PortForwards[idx] = in
					prev.ForwardsUpdated++
				} else {
					next.PortForwards = append(next.PortForwards, in)
					prev.ForwardsAdded++
				}
			}
		}
	}
	if opts.Categories.Secrets && len(incoming.Secrets) > 0 {
		allowed := allowedSecretKeys(incoming, opts.Categories)
		for k, v := range incoming.Secrets {
			if allowed[k] && v != "" {
				prev.SecretsIncluded++
			}
		}
	}
	return next, prev
}
