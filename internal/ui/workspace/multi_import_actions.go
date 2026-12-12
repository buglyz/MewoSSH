package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mewossh/internal/core"
	mewossh "mewossh/internal/ssh"

	"github.com/egoist/mygo"
)

func (c *Controller) OpenMultiImportModal() {
	if c.MultiImport.Open || c.MultiImport.busy() {
		return
	}
	c.ShowTransfers, c.HelpPopoverHosts, c.CmdPaletteOpen = false, false, false
	c.MultiImport = MultiImportModalState{Open: true, Kind: core.ImportSourceAuto}
}

func (c *Controller) PickMultiImportSource(kind core.ImportSourceKind, pickDir bool) {
	if c.Win == nil || c.MultiImport.busy() {
		return
	}
	c.MultiImport.picking = true
	opts := mygo.OpenDialogOptions{Parent: c.Win, Title: trUI("选择主机配置目录"), Directory: pickDir}
	if !pickDir {
		opts.Title = trUI("选择主机配置文件")
		opts.Filters = []mygo.FileFilter{
			{Name: trUI("主机配置文件"), Extensions: []string{"mxtsessions", "ini", "yaml", "yml", "sessions", "csv", "json", "xsh", "reg", "config"}},
			// OpenSSH's extensionless `config` also needs this filter.
			{Name: trUI("所有文件"), Extensions: []string{"*"}},
		}
	}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		c.PostUI(func() {
			c.MultiImport.picking = false
			if err != nil {
				c.MultiImport.ErrorMsg = trUI("打开文件选择器失败：") + err.Error()
			} else if len(paths) > 0 {
				c.ScanMultiImportPathAsync(paths[0], kind)
			}
		})
	}()
}

func (c *Controller) ScanMultiImportPathAsync(path string, kind core.ImportSourceKind) {
	if c.MultiImport.busy() {
		return
	}
	if kind == "" {
		kind = core.ImportSourceAuto
	}
	c.MultiImport.Kind, c.MultiImport.Scanning, c.MultiImport.ErrorMsg = kind, true, ""
	go func() {
		batch, err := readMultiImportBatch(path, kind)
		c.PostUI(func() {
			if err != nil {
				c.MultiImport.Scanning = false
				c.MultiImport.ErrorMsg = trUI("扫描失败：") + err.Error()
				return
			}
			c.MultiImport.ApplyBatchResult(path, batch)
		})
	}()
}

func readMultiImportBatch(path string, kind core.ImportSourceKind) (core.ImportBatchResult, error) {
	if kind != core.ImportSourceTermiusJSON {
		return core.ImportSessionsFromPath(path, kind)
	}
	info, _ := os.Stat(path)
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case info != nil && info.IsDir():
		kind = core.ImportSourceAuto
	case ext == ".csv":
		kind = core.ImportSourceTermiusCSV
	case ext == ".json":
		// Explicit Termius selection also accepts JSON exports with generic names.
	default:
		kind = core.ImportSourceAuto // Also recognizes extensionless SSH config exports.
	}
	batch, err := core.ImportSessionsFromPath(path, kind)
	if kind == core.ImportSourceAuto {
		batch.Sessions = slices.DeleteFunc(batch.Sessions, func(s core.ImportedSession) bool {
			return s.Source != core.ImportSourceTermiusJSON && s.Source != core.ImportSourceTermiusCSV && s.Source != core.ImportSourceSSHConfig
		})
	}
	return batch, err
}

func (c *Controller) ScanLocalSSHConfigIntoMultiImport() {
	if c.MultiImport.busy() {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		c.MultiImport.ErrorMsg = trUI("无法找到本机 SSH 配置目录")
		return
	}
	c.ScanMultiImportPathAsync(filepath.Join(home, ".ssh", "config"), core.ImportSourceSSHConfig)
}

func (c *Controller) ConfirmMultiImportAsync(selected []core.ImportedSession) {
	if len(selected) == 0 || c.MultiImport.busy() {
		return
	}
	c.MultiImport.Importing, c.MultiImport.ErrorMsg = true, ""
	folderID := c.ActiveFolderID
	sessions, existingKeys := slices.Clone(selected), slices.Clone(c.SSHKeys)
	go func() {
		ctx := context.Background()
		keyIDs := make(map[string]string, len(existingKeys))
		for _, key := range existingKeys {
			if key.PrivateKeySecretID != "" {
				keyIDs[key.FingerprintSHA256] = key.ID
			}
		}
		added, updated, failed, skippedKeys := 0, 0, 0, 0
		for _, session := range sessions {
			conn := session.ToConnection()
			conn.FolderID = folderID
			if session.IdentityFile != "" {
				conn.KeyID = c.importSessionIdentity(ctx, session, conn.Name, keyIDs)
				if conn.KeyID == "" {
					skippedKeys++
				} else {
					conn.AuthType = core.AuthKey
				}
			}
			if conn.AuthType == core.AuthKey && conn.KeyID == "" {
				// A key that needs a passphrase or is unavailable can be added
				// later. Upsert retains any existing credential for this endpoint.
				conn.AuthType = core.AuthAgent
			}
			_, isNew, err := c.Store.UpsertImportedConnection(ctx, conn)
			switch {
			case err != nil:
				failed++
			case isNew:
				added++
			default:
				updated++
			}
		}
		conns, connErr := c.Store.ListConnections(ctx)
		keys, keyErr := c.Store.ListSSHKeys(ctx)
		summary := fmt.Sprintf(trUI("新增 %d / 更新 %d"), added, updated)
		if skippedKeys > 0 {
			summary += fmt.Sprintf(trUI(" · 跳过 %d 项私钥"), skippedKeys)
		}
		c.PostUI(func() {
			c.MultiImport.Importing = false
			if connErr == nil || keyErr == nil {
				if connErr != nil {
					conns = c.Connections
				}
				if keyErr != nil {
					keys = c.SSHKeys
				}
				c.applyHostCatalog(conns, keys)
				c.RefreshTrayMenu()
			}
			if failed > 0 {
				summary += fmt.Sprintf(trUI(" / 失败 %d"), failed)
			}
			if connErr != nil || keyErr != nil {
				summary += trUI(" · 列表刷新失败")
			}
			if failed > 0 || connErr != nil || keyErr != nil {
				c.MultiImport.ErrorMsg = summary
				c.PushToast(ToastError, summary)
				return
			}
			c.MultiImport.Open = false
			c.PushToast(ToastSuccess, trUI("导入完成：")+summary)
		})
	}()
}

// Import only usable, unencrypted keys here; password prompts belong to the
// Vault workflow. Sharing a fingerprint also avoids duplicating keys on retry.
func (c *Controller) importSessionIdentity(ctx context.Context, s core.ImportedSession, name string, keyIDs map[string]string) string {
	if c.Vault.IsLocked() {
		return ""
	}
	path := s.IdentityFile
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		path = filepath.Join(home, path[2:])
	} else if !filepath.IsAbs(path) && s.SourceFile != "" {
		path = filepath.Join(filepath.Dir(s.SourceFile), path)
	}
	const maxKeyBytes = 256 * 1024
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxKeyBytes {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxKeyBytes+1))
	defer clear(raw)
	if err != nil || len(raw) > maxKeyBytes || ValidatePrivateKeyCandidate(raw) != nil {
		return ""
	}
	_, pub, fingerprint, bits, err := mewossh.ParsePrivateKeyAny(raw, nil)
	if err != nil {
		return ""
	}
	if id := keyIDs[fingerprint]; id != "" {
		return id
	}
	algo := "Ed25519"
	if strings.HasPrefix(pub, "ssh-rsa") {
		algo = "RSA"
	} else if strings.HasPrefix(pub, "ecdsa-") {
		algo = "ECDSA"
	}
	key, err := c.Store.CreateSSHKey(ctx, c.Vault, core.SSHKeyRecord{
		Name: name + "-key", Algorithm: algo, Bits: bits, FingerprintSHA256: fingerprint, PublicKey: pub,
	}, raw, nil)
	if err != nil {
		return ""
	}
	keyIDs[fingerprint] = key.ID
	return key.ID
}
