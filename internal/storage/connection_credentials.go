package storage

import (
	"context"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

// SaveConnectionWithCredentials commits a host and any replacement secrets
// together. Blank fields keep the existing secret references.
func (s *Store) SaveConnectionWithCredentials(ctx context.Context, v *vault.EnvelopeVault, c core.Connection, password, totp []byte) (core.Connection, error) {
	stmts := make([]sqlite.Statement, 0, 3)
	for _, sec := range []struct {
		id    *string
		kind  core.SecretKind
		value []byte
	}{{&c.CredentialSecretID, core.SecretPassword, password}, {&c.TOTPSecretID, core.SecretTOTPSeed, totp}} {
		if len(sec.value) == 0 {
			continue
		}
		if *sec.id == "" {
			*sec.id = NewID("sec")
		}
		stmt, err := encryptedSecretStatement(v, *sec.id, sec.kind, sec.value)
		if err != nil {
			return core.Connection{}, err
		}
		stmts = append(stmts, stmt)
	}
	c, stmt := connectionStatement(c)
	_, err := s.db.Transaction(ctx, append(stmts, stmt))
	return c, err
}

// SaveProxyWithPassword replaces a proxy password only when one is supplied.
func (s *Store) SaveProxyWithPassword(ctx context.Context, v *vault.EnvelopeVault, p core.ProxyConfig, password []byte) (core.ProxyConfig, error) {
	if len(password) == 0 {
		return s.SaveProxy(ctx, p)
	}
	if p.PasswordSecretID == "" {
		p.PasswordSecretID = NewID("sec")
	}
	secret, err := encryptedSecretStatement(v, p.PasswordSecretID, core.SecretProxyPassword, password)
	if err != nil {
		return core.ProxyConfig{}, err
	}
	p, stmt := proxyStatement(p)
	_, err = s.db.Transaction(ctx, []sqlite.Statement{secret, stmt})
	return p, err
}
