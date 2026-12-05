package storage

import (
	"context"
	"fmt"

	"mewossh/internal/core"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/plugins/sqlite"
)

type BackupAssets struct {
	Folders      []core.Folder           `json:"folders"`
	Connections  []core.Connection       `json:"connections"`
	SSHKeyGroups []core.SSHKeyGroup      `json:"ssh_key_groups"`
	SSHKeys      []core.SSHKeyRecord     `json:"ssh_keys"`
	KnownHosts   []core.KnownHostRecord  `json:"known_hosts"`
	PortForwards []core.PortForwardRule  `json:"port_forwards"`
	Proxies      []core.ProxyConfig      `json:"proxies"`
	Snippets     []core.Snippet          `json:"snippets"`
	Secrets      []DecryptedSecretRecord `json:"secrets"`
}

// RestoreBackup merges portable assets and re-encrypts their credentials as a
// single transaction. Any invalid record leaves the original database intact.
func (s *Store) RestoreBackup(ctx context.Context, v *vault.EnvelopeVault, data BackupAssets) error {
	var statements []sqlite.Statement
	for _, sec := range data.Secrets {
		if sec.ID == "" {
			return fmt.Errorf("恢复凭据缺少标识")
		}
		stmt, err := encryptedSecretStatement(v, sec.ID, sec.Kind, sec.Plaintext)
		if err != nil {
			return fmt.Errorf("准备恢复凭据: %w", err)
		}
		statements = append(statements, stmt)
	}
	for _, folder := range data.Folders {
		_, stmt := folderStatement(folder)
		statements = append(statements, stmt)
	}
	for _, group := range data.SSHKeyGroups {
		_, stmt, err := keyGroupStatement(group)
		if err != nil {
			return fmt.Errorf("准备恢复密钥分组: %w", err)
		}
		statements = append(statements, stmt)
	}
	for _, key := range data.SSHKeys {
		// Older backups omit group information; preserve any local assignment.
		_, stmt := sshKeyStatement(key, data.SSHKeyGroups == nil)
		statements = append(statements, stmt)
	}
	for _, known := range data.KnownHosts {
		statements = append(statements, knownHostStatement(known))
	}
	for _, proxy := range data.Proxies {
		_, stmt := proxyStatement(proxy)
		statements = append(statements, stmt)
	}
	for _, conn := range data.Connections {
		_, stmt := connectionStatement(conn)
		statements = append(statements, stmt)
	}
	for _, rule := range data.PortForwards {
		_, stmt := portForwardStatement(rule)
		statements = append(statements, stmt)
	}
	for _, snippet := range data.Snippets {
		_, stmt := snippetStatement(snippet)
		statements = append(statements, stmt)
	}
	if len(statements) == 0 {
		return nil
	}
	if _, err := s.db.Transaction(ctx, statements); err != nil {
		return fmt.Errorf("恢复备份失败: %w", err)
	}
	return nil
}
