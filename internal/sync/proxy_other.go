//go:build !windows

package sync

import "net/url"

func osSystemProxy(*url.URL) (*url.URL, error) {
	return nil, nil
}
