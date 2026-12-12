//go:build windows

package sync

import (
	"net/url"

	"golang.org/x/sys/windows/registry"
)

func osSystemProxy(target *url.URL) (*url.URL, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil, nil
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return nil, nil
	}
	override, _, _ := k.GetStringValue("ProxyOverride")
	return resolveWindowsProxy(target, server, override)
}
