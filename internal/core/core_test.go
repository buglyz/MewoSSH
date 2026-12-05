package core

import "testing"

func TestSnippetExtractAndRender(t *testing.T) {
	tmpl := "tail -n {{lines=200}} /var/log/nginx/{{service=api}}.log | grep {{service}}"
	vars := ExtractSnippetVars(tmpl)
	if len(vars) != 2 {
		t.Fatalf("expected 2 unique vars, got %d", len(vars))
	}
	if vars[0].Name != "lines" || vars[0].Default != "200" {
		t.Fatalf("unexpected var[0]: %+v", vars[0])
	}
	if vars[1].Name != "service" || vars[1].Default != "api" {
		t.Fatalf("unexpected var[1]: %+v", vars[1])
	}

	got := RenderSnippet(tmpl, map[string]string{"service": "gateway"})
	want := "tail -n 200 /var/log/nginx/gateway.log | grep gateway"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseQuickConnect(t *testing.T) {
	c, err := ParseQuickConnect("ssh -p 2222 -J hk-bastion,sg-jump ops@10.24.0.18")
	if err != nil {
		t.Fatalf("ParseQuickConnect failed: %v", err)
	}
	if c.Username != "ops" || c.Host != "10.24.0.18" || c.Port != 2222 {
		t.Fatalf("unexpected parsed target: %+v", c)
	}
	if len(c.JumpChain) != 2 || c.JumpChain[0] != "hk-bastion" || c.JumpChain[1] != "sg-jump" {
		t.Fatalf("unexpected jump chain: %+v", c.JumpChain)
	}
}

func TestQuickConnectRejectsInvalidOrAmbiguousTargets(t *testing.T) {
	for _, input := range []string{"ssh -p abc user@host", "host:65536", "user@host `arg`", "ssh -J host,,bastion target", "http://host", "@host"} {
		if _, err := ParseQuickConnect(input); err == nil {
			t.Errorf("parsed malformed connection %q", input)
		}
	}
	conn, err := ParseQuickConnect("ops@[2001:db8::1]:19")
	if err != nil || conn.Host != "2001:db8::1" || conn.Port != 19 || conn.Username != "ops" {
		t.Fatalf("failed to parse a valid IPv6 destination: %+v (%v)", conn, err)
	}
}

func TestParseSSHConfigText(t *testing.T) {
	cfg := `
Host *
    User ubuntu
    Port 22

Host hk-bastion
    HostName 45.207.31.12
    User secadmin
    Port 58222

Host prod-api-01 prod-worker-*
    HostName 10.24.0.18
    ProxyJump hk-bastion
`
	hosts := ParseSSHConfigText(cfg)
	if len(hosts) != 2 {
		t.Fatalf("expected 2 concrete hosts (skipping wildcard), got %d: %+v", len(hosts), hosts)
	}
	if hosts[0].Alias != "hk-bastion" || hosts[0].Port != 58222 || hosts[0].User != "secadmin" {
		t.Fatalf("unexpected bastion host: %+v", hosts[0])
	}
	if hosts[1].Alias != "prod-api-01" || hosts[1].User != "ubuntu" || len(hosts[1].ProxyJump) != 1 || hosts[1].ProxyJump[0] != "hk-bastion" {
		t.Fatalf("unexpected jump target host: %+v", hosts[1])
	}
}
