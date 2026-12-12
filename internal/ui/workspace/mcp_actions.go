package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mewossh/internal/audit"
	"mewossh/internal/core"
	"mewossh/internal/mcp"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

func (c *Controller) loadMCPSettings(ctx context.Context) {
	st := &c.MCPSettings
	var err error
	st.Settings, err = mcp.LoadSettings(ctx, c.Store)
	if err != nil {
		st.Settings = mcp.DefaultSettings()
		c.PushToast(ToastError, trUI("读取 MCP 设置失败"))
	}
	st.ExecutablePath, _ = os.Executable()
	st.DataDir = c.DataDir
	// Agents can launch from a different working directory than the desktop.
	if dir, err := filepath.Abs(st.DataDir); err == nil {
		st.DataDir = dir
	}
}

func (c *Controller) mcpClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *Controller) postMCPUI(fn func()) {
	if !c.mcpClosed() {
		c.PostUI(func() {
			if !c.mcpClosed() {
				fn()
			}
		})
	}
}

func (c *Controller) OpenMCPClientImportPage() {
	if c.mcpClosed() {
		return
	}
	c.MCPSettings.Subtab = mcpClientTab
	c.openSettingsPage(settingsMCP)
	c.RefreshMCPClientsAsync()
}

func (c *Controller) UpdateMCPSettingsAsync(next mcp.Settings) {
	st := &c.MCPSettings
	if c.mcpClosed() || st.BusySave || next == st.Settings {
		return
	}
	st.BusySave = true
	c.mcpWrites.Add(1)
	go func() {
		defer c.mcpWrites.Done()
		err := mcp.SaveSettings(context.Background(), c.Store, next)
		c.postMCPUI(func() {
			st.BusySave = false
			if err != nil {
				c.PushToast(ToastError, trUI("保存 MCP 设置失败"))
				return
			}
			st.Settings = next
			c.invalidateMCPSelfTest()
			c.PushToast(ToastSuccess, trUI("MCP 设置已保存"))
		})
	}()
}

func (c *Controller) ToggleHostMCPAccessAsync(connID string, allow bool) {
	if connID == "" || c.mcpClosed() {
		return
	}
	if !slices.ContainsFunc(c.Connections, func(conn core.Connection) bool { return conn.ID == connID }) {
		c.PushToast(ToastError, trUI("未找到要授权的主机"))
		return
	}
	c.saveMCPHostPermissionsAsync(connID, allow)
}

func (c *Controller) SetAllHostsMCPAccessAsync(allow bool) {
	c.saveMCPHostPermissionsAsync("", allow)
}

func (c *Controller) saveMCPHostPermissionsAsync(connID string, allow bool) {
	st := &c.MCPSettings
	if c.mcpClosed() || st.BusyHostID != "" || st.BusyAllHosts {
		return
	}
	st.BusyHostID, st.BusyAllHosts = connID, connID == ""
	c.mcpWrites.Add(1)
	go func() {
		defer c.mcpWrites.Done()
		ctx := context.Background()
		// SaveConnection replaces a full record. Use the current SQLite rows,
		// not the potentially older host records from the rendered settings.
		conns, err := c.Store.ListConnections(ctx)
		applied := make(map[string]struct{}, len(conns))
		var single core.Connection
		changed := 0
		if err == nil {
			for _, conn := range conns {
				if connID != "" && conn.ID != connID {
					continue
				}
				if conn.AllowMCP != allow {
					conn.AllowMCP = allow
					conn, err = c.Store.SaveConnection(ctx, conn)
					if err != nil {
						break
					}
					changed++
				}
				applied[conn.ID] = struct{}{}
				if connID != "" {
					single = conn
					break
				}
			}
		}
		c.postMCPUI(func() {
			st.BusyHostID, st.BusyAllHosts = "", false
			var updated []core.Connection
			// Publish only the bits confirmed in SQLite; preserve newer catalog
			// edits and the user's host order/selection on the UI thread.
			for i, conn := range c.Connections {
				if _, ok := applied[conn.ID]; ok && conn.AllowMCP != allow {
					if updated == nil {
						updated = slices.Clone(c.Connections)
					}
					updated[i].AllowMCP = allow
				}
			}
			if updated != nil {
				c.Connections = updated
			}
			if changed != 0 || updated != nil {
				c.invalidateMCPSelfTest()
			}
			switch {
			case err != nil && changed != 0:
				c.PushToast(ToastError, fmt.Sprintf(trUI("保存 MCP 主机授权失败，已更新 %d 台主机"), changed))
			case err != nil:
				c.PushToast(ToastError, trUI("保存 MCP 主机授权失败"))
			case connID != "" && single.ID == "":
				c.PushToast(ToastError, trUI("该主机已移除，未更改 MCP 授权"))
			case connID != "":
				label := trUI("已关闭 MCP 访问：")
				if allow {
					label = trUI("已授权 MCP 访问：")
				}
				name := mcpHostName(single, c.PrivacyMask)
				if name == "" {
					name = mcpHostAddress(single, c.PrivacyMask)
				}
				c.PushToast(ToastSuccess, label+name)
			case allow:
				c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已授权 %d 台主机的 MCP 访问"), len(applied)))
			default:
				c.PushToast(ToastSuccess, fmt.Sprintf(trUI("已关闭 %d 台主机的 MCP 访问"), len(applied)))
			}
		})
	}()
}

func (c *Controller) mcpInstallTarget() mcp.InstallTarget {
	st := &c.MCPSettings
	if st.mcpInstallTargetOverride != nil {
		return *st.mcpInstallTargetOverride
	}
	return mcp.InstallTarget{ExecutablePath: st.ExecutablePath, DataDir: st.DataDir}
}

func (c *Controller) RefreshMCPClientsAsync() {
	st := &c.MCPSettings
	if c.mcpClosed() || st.ClientsLoading || st.BusyClientID != "" {
		return
	}
	c.mcpClientReq++
	request, target := c.mcpClientReq, c.mcpInstallTarget()
	st.ClientsLoading = true
	go func() {
		clients := mcp.DetectClients(target)
		c.postMCPUI(func() {
			if request != c.mcpClientReq {
				return
			}
			st.Clients, st.ClientsLoaded, st.ClientsLoading = clients, true, false
		})
	}()
}

func (c *Controller) InstallMCPClientAsync(id mcp.ClientID) {
	c.changeMCPClientAsync(id, true)
}

func (c *Controller) UninstallMCPClientAsync(id mcp.ClientID) {
	c.changeMCPClientAsync(id, false)
}

func (c *Controller) changeMCPClientAsync(id mcp.ClientID, install bool) {
	st := &c.MCPSettings
	if c.mcpClosed() || id == "" || st.BusyClientID != "" {
		return
	}
	c.mcpClientReq++
	request, target := c.mcpClientReq, c.mcpInstallTarget()
	st.BusyClientID, st.ClientsLoading = id, false
	st.ClientStatusMsg, st.clientDetail, st.clientBackup = "", "", ""
	st.ClientStatusErr = false
	c.mcpWrites.Add(1)
	go func() {
		defer c.mcpWrites.Done()
		action := mcp.UninstallClient
		if install {
			action = mcp.InstallClient
		}
		result, err := action(id, target)
		clients := mcp.DetectClients(target)
		c.postMCPUI(func() {
			if request != c.mcpClientReq {
				return
			}
			st.BusyClientID = ""
			st.Clients, st.ClientsLoaded = clients, true
			st.ClientStatusErr, st.clientBackup = err != nil, result.BackupPath
			name := result.Client.Name
			if name == "" {
				if i := slices.IndexFunc(clients, func(client mcp.ClientInfo) bool { return client.ID == id }); i >= 0 {
					name = clients[i].Name
				} else {
					name = string(id)
				}
			}
			name = aiDisplayText(name, c.PrivacyMask)
			kind := ToastSuccess
			switch {
			case err != nil:
				kind, st.clientDetail = ToastError, err.Error()
				if install {
					st.ClientStatusMsg = trUI("导入失败：") + name
				} else {
					st.ClientStatusMsg = trUI("移除失败：") + name
				}
			case install && result.Changed:
				st.ClientStatusMsg = trUI("已导入到 ") + name + trUI("（重启生效）")
			case install:
				st.ClientStatusMsg = name + trUI(" 已接入，配置已是最新")
			case result.Changed:
				st.ClientStatusMsg = trUI("已从 ") + name + trUI(" 移除 MewoSSH MCP")
			default:
				st.ClientStatusMsg = name + trUI(" 未配置 MewoSSH MCP")
			}
			c.PushToast(kind, st.ClientStatusMsg)
		})
	}()
}

func (c *Controller) SelfTestMCPAsync() {
	st := &c.MCPSettings
	if c.mcpClosed() || st.SelfTestBusy || st.BusySave || st.BusyHostID != "" || st.BusyAllHosts {
		return
	}
	c.mcpTestReq++
	request, version := c.mcpTestReq, mygo.App.Version()
	st.SelfTestBusy, st.SelfTestDone = true, false
	// Keep the shared store open until the probe releases it.
	c.mcpWrites.Add(1)
	go func() {
		defer c.mcpWrites.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result := mcp.SelfTestStore(ctx, c.Store, version)
		c.postMCPUI(func() {
			if request != c.mcpTestReq {
				return
			}
			st.SelfTestBusy, st.SelfTestDone, st.SelfTestResult = false, true, result
			if !result.OK {
				c.PushToast(ToastError, trUI("MCP 自检异常"))
			}
		})
	}()
}

func (c *Controller) invalidateMCPSelfTest() {
	c.mcpTestReq++
	c.MCPSettings.SelfTestBusy, c.MCPSettings.SelfTestDone = false, false
	c.MCPSettings.SelfTestResult = mcp.SelfTestResult{}
}

func (c *Controller) auditPath() string { return filepath.Join(c.DataDir, audit.FileName) }

func (c *Controller) RefreshAuditLogAsync(hostFilter string) {
	if c.mcpClosed() {
		return
	}
	c.auditRequest++
	request, path := c.auditRequest, c.auditPath()
	hostFilter = strings.TrimSpace(hostFilter)
	st := &c.MCPSettings
	st.AuditHostFilter, st.AuditLoading, st.AuditError, st.CopiedAudit, st.AuditPage = hostFilter, true, "", false, 0
	go func() {
		verified, entries, err := audit.VerifyAndQuery(path, audit.QueryFilter{Host: hostFilter, Limit: mcpAuditLimit})
		c.postMCPUI(func() {
			if c.auditRequest != request {
				return
			}
			st.AuditLoading, st.AuditVerify, st.AuditEntries = false, verified, entries
			st.auditQueryHost = hostFilter
			if err != nil {
				st.AuditError = trUI("读取审计日志失败")
			}
		})
	}()
}

func (c *Controller) mcpSettingsCallbacks() MCPSettingsCallbacks {
	copyText := func(text, label string, copied *bool) {
		if err := mygo.Clipboard.Write(transfer.TextData(text), mygo.ClipboardOptions{Concealed: c.PrivacyMask}); err != nil {
			*copied = false
			c.PushToast(ToastError, trUI("复制")+label+trUI("失败"))
		}
	}
	return MCPSettingsCallbacks{
		PrivacyMask: c.PrivacyMask, Hosts: c.Connections, monoAlias: c.resolvedCustomFonts.MonoAlias,
		OnUpdateSettings:  c.UpdateMCPSettingsAsync,
		OnToggleHostMCP:   c.ToggleHostMCPAccessAsync,
		OnSetAllHostsMCP:  c.SetAllHostsMCPAccessAsync,
		OnSelfTest:        c.SelfTestMCPAsync,
		OnRefreshClients:  c.RefreshMCPClientsAsync,
		OnInstallClient:   c.InstallMCPClientAsync,
		OnUninstallClient: c.UninstallMCPClientAsync,
		OnRefreshAudit:    c.RefreshAuditLogAsync,
		OnCopyMCPConfig:   func(snippet string) { copyText(snippet, trUI("配置"), &c.MCPSettings.CopiedSnippet) },
		OnCopyAudit:       func(text string) { copyText(text, trUI("日志"), &c.MCPSettings.CopiedAudit) },
	}
}
