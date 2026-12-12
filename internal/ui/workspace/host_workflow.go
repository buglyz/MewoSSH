package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"
	mewossh "mewossh/internal/ssh"
	"mewossh/internal/ui/theme"
	"mewossh/internal/vault"

	"github.com/egoist/mygo/ui"
)

// dialCatalog captures the immutable connection metadata used by a worker.
type dialCatalog struct {
	connections []core.Connection
	keys        []core.SSHKeyRecord
	proxies     []core.ProxyConfig
}

func (c *Controller) dialCatalog() dialCatalog {
	return dialCatalog{slices.Clone(c.Connections), slices.Clone(c.SSHKeys), slices.Clone(c.Proxies)}
}

func (catalog dialCatalog) route(target core.Connection) ([]core.Connection, error) {
	const maxRouteSize = 8 // Matches the SSH transport's route limit.
	stack := make(map[string]bool)
	var route []core.Connection
	// Match aliases before bare hosts, which may have several saved identities.
	var expand func(core.Connection) error
	expand = func(conn core.Connection) error {
		id := conn.ID
		if id == "" {
			id = strings.ToLower(conn.Username + "@" + conn.Host + ":" + strconv.Itoa(conn.Port))
		}
		if stack[id] {
			return errors.New(trUI("检测到循环 ProxyJump 跳板配置"))
		}
		if len(stack)+len(route) >= maxRouteSize {
			return errors.New(trUI("SSH 连接链最多支持 8 个节点"))
		}
		stack[id] = true
		defer delete(stack, id)
		if conn.ProxyID != "" && !slices.ContainsFunc(catalog.proxies, func(p core.ProxyConfig) bool { return p.ID == conn.ProxyID }) {
			return errors.New(trUI("连接使用的出站代理已移除，请重新选择"))
		}
		for i, ref := range conn.JumpChain {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			at := slices.IndexFunc(catalog.connections, func(c core.Connection) bool { return c.ID == ref })
			if at < 0 {
				at = slices.IndexFunc(catalog.connections, func(c core.Connection) bool { return strings.EqualFold(c.Name, ref) })
			}
			if at < 0 {
				at = slices.IndexFunc(catalog.connections, func(c core.Connection) bool { return strings.EqualFold(c.Host, ref) })
			}
			if at >= 0 {
				if err := expand(catalog.connections[at]); err != nil {
					return err
				}
				continue
			}
			hop, err := parseJumpTarget(ref)
			if err != nil {
				return fmt.Errorf(trUI("第 %d 个跳板配置无效"), i+1)
			}
			if err := expand(hop); err != nil {
				return err
			}
		}
		route = append(route, conn)
		return nil
	}
	if err := expand(target); err != nil {
		return nil, err
	}
	return route, nil
}

func parseJumpTarget(ref string) (core.Connection, error) {
	hop, err := core.ParseQuickConnect(ref)
	if err != nil {
		return core.Connection{}, err
	}
	// Saved IDs whose referenced host disappeared are not DNS aliases.
	if _, ok := forwardHost(hop.Host); !ok || strings.HasPrefix(hop.Host, "conn_") || len(hop.JumpChain) != 0 {
		return core.Connection{}, errors.New(trUI("跳板地址无效"))
	}
	return hop, nil
}

func (c *Controller) resolveHopChainFrom(ctx context.Context, target core.Connection, connections []core.Connection, keys []core.SSHKeyRecord, proxies []core.ProxyConfig) ([]mewossh.ResolvedHop, error) {
	return c.resolveRoute(ctx, target, dialCatalog{connections, keys, proxies}, hostDraftSecrets{})
}

func (c *Controller) resolveRoute(ctx context.Context, target core.Connection, catalog dialCatalog, draft hostDraftSecrets) ([]mewossh.ResolvedHop, error) {
	route, err := catalog.route(target)
	if err != nil {
		return nil, err
	}
	get := func(id string, kind core.SecretKind, label string) ([]byte, error) {
		if id == "" {
			return nil, nil
		}
		data, err := c.Store.GetSecret(ctx, c.Vault, id, kind)
		if err != nil {
			return nil, fmt.Errorf(trUI("读取已保存的%s失败：%w"), label, err)
		}
		return data, nil
	}
	var resolved []mewossh.ResolvedHop
	for i, h := range route {
		rh := mewossh.ResolvedHop{Conn: h}
		resolved = append(resolved, rh)
		current := &resolved[len(resolved)-1]
		isTarget := i == len(route)-1
		if isTarget && draft.password != "" {
			current.Password = draft.password
		} else if h.CredentialSecretID != "" {
			pw, e := get(h.CredentialSecretID, core.SecretPassword, trUI("登录密码"))
			if e != nil {
				clearRouteSecrets(resolved)
				return nil, e
			}
			current.Password = string(pw)
			clear(pw)
		}
		if h.KeyID != "" {
			at := slices.IndexFunc(catalog.keys, func(k core.SSHKeyRecord) bool { return k.ID == h.KeyID })
			if at < 0 {
				clearRouteSecrets(resolved)
				return nil, errors.New(trUI("连接使用的 SSH 密钥已移除，请重新选择"))
			}
			key := catalog.keys[at]
			current.PrivateKey, err = get(key.PrivateKeySecretID, core.SecretPrivateKey, trUI("SSH 私钥"))
			if err == nil {
				current.Passphrase, err = get(key.PassphraseSecretID, core.SecretKeyPassphrase, trUI("私钥口令"))
			}
			if err != nil {
				clearRouteSecrets(resolved)
				return nil, err
			}
		}
		if isTarget && draft.totp != "" {
			current.TOTPSeed = draft.totp
		} else if h.TOTPSecretID != "" {
			seed, e := get(h.TOTPSecretID, core.SecretTOTPSeed, trUI("TOTP 密钥"))
			if e != nil {
				clearRouteSecrets(resolved)
				return nil, e
			}
			current.TOTPSeed = string(seed)
			clear(seed)
		}
		if h.ProxyID != "" {
			at := slices.IndexFunc(catalog.proxies, func(p core.ProxyConfig) bool { return p.ID == h.ProxyID })
			current.Proxy = &catalog.proxies[at] // Validated by route.
			pw, e := get(current.Proxy.PasswordSecretID, core.SecretProxyPassword, trUI("代理密码"))
			if e != nil {
				clearRouteSecrets(resolved)
				return nil, e
			}
			current.ProxyPass = string(pw)
			clear(pw)
		}
	}
	return resolved, nil
}

func clearRouteSecrets(route []mewossh.ResolvedHop) {
	for i := range route {
		clear(route[i].PrivateKey)
		clear(route[i].Passphrase)
		route[i].PrivateKey, route[i].Passphrase = nil, nil
		route[i].Password, route[i].TOTPSeed, route[i].ProxyPass = "", "", ""
	}
}

// The SSH callback identifies the hop by label. Ambiguous labels must never
// make a jump host's password overwrite the destination's saved password.
func authConnectionID(route []mewossh.ResolvedHop, label string) string {
	id, matches := "", 0
	for _, hop := range route {
		if hop.Conn.Name == label {
			id, matches = hop.Conn.ID, matches+1
		}
	}
	if matches != 1 {
		return ""
	}
	return id
}

func inputPort(value string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New(trUI("端口应为 1–65535"))
	}
	return port, nil
}

type hostDraftSecrets struct{ password, totp string }

func (form *HostFormState) splitHostAddressPaste(raw string, replacement *string) bool {
	if form.Testing || form.Saving {
		return true
	}
	if _, plain := forwardHost(raw); plain {
		// Let a plain address insert normally; keep the port and username
		// already set in this draft.
		return false
	}
	host, user, port, ok := core.ParseQuickHostPaste(raw)
	if !ok {
		return false
	}
	*replacement, form.Port = host, strconv.Itoa(port)
	if user != "" {
		form.User = user
	}
	return true
}

// parseHostDraft validates the entire draft before touching persisted data.
func parseHostDraft(form HostFormState, catalog dialCatalog) (core.Connection, hostDraftSecrets, error) {
	var result core.Connection
	var creds hostDraftSecrets
	host, ok := forwardHost(form.Host)
	if !ok {
		return result, creds, errors.New(trUI("请输入有效的主机名或 IP 地址"))
	}
	port, err := inputPort(form.Port)
	if err != nil {
		return result, creds, err
	}
	if form.EditingID != "" {
		i := slices.IndexFunc(catalog.connections, func(it core.Connection) bool { return it.ID == form.EditingID })
		if i < 0 {
			return result, creds, errors.New(trUI("该主机已移除"))
		}
		result = catalog.connections[i]
	}
	result.FolderID, result.Favorite = form.FolderID, form.Favorite
	result.GroupName, result.Name = strings.TrimSpace(form.Group), strings.TrimSpace(form.Name)
	result.Host, result.Port, result.Username = host, port, strings.TrimSpace(form.User)
	if result.Name == "" {
		result.Name = host
	}
	if result.Username == "" {
		result.Username = "root"
	}

	switch form.AuthTypeIdx {
	case 0:
		if form.SelectedKeyID == "" || !slices.ContainsFunc(catalog.keys, func(k core.SSHKeyRecord) bool { return k.ID == form.SelectedKeyID }) {
			return result, creds, errors.New(trUI("请选择可用的 SSH 密钥"))
		}
		result.AuthType, result.KeyID = core.AuthKey, form.SelectedKeyID
	case 1:
		result.AuthType, result.KeyID = core.AuthPassword, ""
		creds.password = form.PasswordInput
	case 2:
		result.AuthType, result.KeyID = core.AuthAgent, ""
	default:
		return result, creds, errors.New(trUI("请选择认证方式"))
	}
	creds.totp = strings.TrimSpace(form.TOTPSeedInput)
	if creds.totp != "" {
		if _, err := mewossh.GenerateTOTP(creds.totp, time.Now()); err != nil {
			return result, creds, errors.New(trUI("TOTP 密钥格式无效"))
		}
	}
	result.ProxyID = form.ProxyID
	result.JumpChain, result.Tags = nil, nil
	for _, text := range strings.Split(form.JumpHost, ",") {
		if v := strings.TrimSpace(text); v != "" {
			result.JumpChain = append(result.JumpChain, v)
		}
	}
	for _, text := range strings.Split(form.TagsInput, ",") {
		if v := strings.TrimPrefix(strings.TrimSpace(text), "#"); v != "" {
			result.Tags = append(result.Tags, v)
		}
	}
	result.InitialDir, result.AllowLegacyCrypto = strings.TrimSpace(form.InitialDir), form.LegacyCrypto
	result.AllowMCP = form.AllowMCP
	result.MonitorEnabled = !form.MonitorOff
	if !form.KeepAlive {
		result.KeepAliveSec = 0
	} else if result.KeepAliveSec == 0 {
		result.KeepAliveSec = 15
	}
	if _, err := catalog.route(result); err != nil {
		return result, creds, err
	}
	return result, creds, nil
}

func (c *Controller) runHostFormAction(test, connect bool) {
	if c.HostForm.Testing || c.HostForm.Saving {
		return
	}
	catalog := c.dialCatalog()
	conn, draft, err := parseHostDraft(c.HostForm, catalog)
	c.HostForm.TestOK = false
	c.HostForm.TestMsg = ""
	if err != nil {
		c.HostForm.TestMsg = err.Error()
		return
	}
	c.HostForm.Testing, c.HostForm.Saving = test, !test
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if test {
			chain, err := c.resolveRoute(ctx, conn, catalog, draft)
			var rtt int64
			if err == nil {
				defer clearRouteSecrets(chain)
				result, dialErr := mewossh.DialChain(ctx, chain, c.Verifier, func(h, q string, echo bool) (string, error) {
					// Test credentials can be supplied interactively, but Test must not save them.
					return c.promptInteractiveAuthFromWorker(ctx, "", h, q, echo)
				})
				err = dialErr
				if result != nil {
					rtt = max(1, result.HandshakeRTT.Milliseconds())
					_ = result.CloseAll()
				}
			}
			c.PostUI(func() {
				c.HostForm.Testing = false
				c.HostForm.TestOK = err == nil
				if err == nil {
					c.HostForm.TestMsg = fmt.Sprintf(trUI("连接成功 · %d ms"), rtt)
				} else {
					c.HostForm.TestMsg = vault.RedactDisplay(vault.SanitizeLogText(err.Error()), c.PrivacyMask, conn.Username)
				}
			})
			return
		}

		pw, seed := []byte(draft.password), []byte(draft.totp)
		defer clear(pw)
		defer clear(seed)
		saved, err := c.Store.SaveConnectionWithCredentials(ctx, c.Vault, conn, pw, seed)
		c.PostUI(func() {
			c.HostForm.Saving = false
			if err != nil {
				c.HostForm.TestMsg = trUI("保存主机失败：") + vault.SanitizeLogText(err.Error())
				return
			}
			c.upsertSavedHost(saved)
			c.HostForm = HostFormState{}
			c.HostModalOpen = false
			if connect {
				c.ConnectSSH(saved)
			} else {
				c.PushToast(ToastSuccess, trUI("已保存主机：")+c.displayConnectionName(saved))
			}
		})
	}()
}

func (c *Controller) upsertSavedHost(saved core.Connection) {
	rows := slices.Clone(c.Connections)
	if i := slices.IndexFunc(rows, func(v core.Connection) bool { return v.ID == saved.ID }); i >= 0 {
		rows[i] = saved
	} else {
		rows = append(rows, saved)
	}
	slices.SortStableFunc(rows, func(a, b core.Connection) int {
		if a.Favorite != b.Favorite {
			if a.Favorite {
				return -1
			}
			return 1
		}
		if a.SortOrder != b.SortOrder {
			return cmp.Compare(a.SortOrder, b.SortOrder)
		}
		if a.LastConnectedAt != b.LastConnectedAt {
			return cmp.Compare(b.LastConnectedAt, a.LastConnectedAt)
		}
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	})
	c.applyHostCatalog(rows, c.SSHKeys)
	c.RefreshTrayMenu()
}

func renderCredentialInput(u *ui.Context, p theme.Palette, key, label, placeholder string, value *string) {
	ui.Column(u).Gap(5).FillWidth().Children(func() {
		ui.Text(u, label).FontSize(11.5).TextColor(p.TextSecondary)
		ui.TextInputBase(u.Key(key), value).Label(label).Password().Placeholder(placeholder).
			Height(controlSize(u, 36)).FillWidth().Padding(0, 11).Radius(8).
			Background(p.SubSheet).Border(1, p.BorderStrong)
	})
}

func (c *Controller) saveProxyDraft() {
	draft := c.ProxyModal
	if draft.Busy {
		return
	}
	host, ok := forwardHost(draft.Host)
	if !ok {
		c.ProxyModal.Error = trUI("请输入有效的代理主机名或 IP 地址")
		return
	}
	port, err := inputPort(draft.Port)
	if err != nil {
		c.ProxyModal.Error = err.Error()
		return
	}
	name := strings.TrimSpace(draft.Name)
	if name == "" {
		name = host
	}
	proxy := core.ProxyConfig{ID: draft.EditingID, Host: host, Port: port, Name: name,
		Username: strings.TrimSpace(draft.Username), Protocol: "socks5"}
	if draft.ProtoIdx == 1 {
		proxy.Protocol = "http"
	}
	if proxy.ID != "" {
		i := slices.IndexFunc(c.Proxies, func(p core.ProxyConfig) bool { return p.ID == proxy.ID })
		if i < 0 {
			c.ProxyModal.Error = trUI("该代理已移除")
			return
		}
		proxy.PasswordSecretID = c.Proxies[i].PasswordSecretID
	}
	c.ProxyModal.Busy, c.ProxyModal.Error = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		password := []byte(draft.Password)
		defer clear(password)
		saved, err := c.Store.SaveProxyWithPassword(ctx, c.Vault, proxy, password)
		c.PostUI(func() {
			c.ProxyModal.Busy = false
			if err != nil {
				c.ProxyModal.Error = trUI("保存代理失败：") + vault.SanitizeLogText(err.Error())
				return
			}
			c.Proxies = slices.DeleteFunc(c.Proxies, func(p core.ProxyConfig) bool { return p.ID == saved.ID })
			c.Proxies = slices.Insert(c.Proxies, 0, saved)
			c.ProxyModal = ProxyDraft{}
			if c.HostModalOpen {
				c.HostForm.ProxyID = saved.ID
			}
			c.PushToast(ToastSuccess, trUI("已保存代理：")+saved.Name)
		})
	}()
}

func (c *Controller) rememberInteractivePassword(connID, answer string) {
	i := slices.IndexFunc(c.Connections, func(c core.Connection) bool { return c.ID == connID })
	if i < 0 {
		return
	}
	conn := c.Connections[i]
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		login := []byte(answer)
		defer clear(login)
		saved, err := c.Store.SaveConnectionWithCredentials(ctx, c.Vault, conn, login, nil)
		c.PostUI(func() {
			if err != nil {
				c.PushToast(ToastError, trUI("保存登录密码失败：")+vault.SanitizeLogText(err.Error()))
				return
			}
			c.upsertSavedHost(saved)
			c.PushToast(ToastSuccess, trUI("已将登录密码存入保险箱"))
		})
	}()
}

func (c *Controller) removeAsset(remove func(context.Context, string) error, id, notice string, apply func()) {
	tid := c.PushToast(ToastLoading, trUI("正在移除…"))
	go func() {
		err := remove(context.Background(), id)
		c.PostUI(func() {
			if err != nil {
				c.FinishToast(tid, ToastError, trUI("移除失败：")+vault.SanitizeLogText(err.Error()))
				return
			}
			apply()
			c.FinishToast(tid, ToastSuccess, vault.RedactDisplay(notice, c.PrivacyMask))
		})
	}()
}
