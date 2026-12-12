package sftp

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	pkgsftp "github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

func clientOptions() []pkgsftp.ClientOption {
	return []pkgsftp.ClientOption{
		pkgsftp.UseConcurrentReads(true), pkgsftp.UseConcurrentWrites(true),
		pkgsftp.MaxPacket(32768), pkgsftp.MaxConcurrentRequestsPerFile(32),
	}
}

// The SSH peer can stop replying even to a channel close. Terminate the
// local pipe first: this wakes both the SFTP packet reader and any writer
// waiting for window space, independently of other SSH channels.
func openChannelClient(ctx context.Context, client *gossh.Client, timer *time.Timer) (*pkgsftp.Client, error) {
	local, peer := net.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = local.Close() })
	ready := make(chan error, 1)
	go func() {
		defer peer.Close()
		ch, requests, err := client.OpenChannel("session", nil)
		if err != nil {
			ready <- err
			return
		}
		defer ch.Close()
		if ctx.Err() != nil {
			return
		}
		go gossh.DiscardRequests(requests)
		go io.Copy(io.Discard, ch.Stderr())
		interrupt := context.AfterFunc(ctx, func() { _ = ch.Close() })
		defer interrupt()
		ok, err := ch.SendRequest("subsystem", true, gossh.Marshal(struct{ Name string }{"sftp"}))
		if err == nil && !ok {
			err = errors.New("远端拒绝了 SFTP 子通道")
		}
		ready <- err
		if err != nil {
			return
		}
		go func() { _, _ = io.Copy(peer, ch); _ = peer.Close() }()
		_, _ = io.Copy(ch, peer)
	}()
	select {
	case err := <-ready:
		if err != nil {
			stop()
			local.Close()
			return nil, err
		}
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	c, err := pkgsftp.NewClientPipe(progressReader{local, timer}, local, clientOptions()...)
	if err != nil {
		stop()
		local.Close()
	}
	return c, err
}

type progressReader struct {
	io.Reader
	timer *time.Timer
}

func (p progressReader) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if n > 0 && p.timer != nil {
		p.timer.Reset(stallTimeout)
	}
	return n, err
}

// WithTransfer leases a bounded, independently interruptible channel for a
// whole job, including its directory walk, metadata checks and final rename.
func (s *Service) WithTransfer(parent context.Context, run func(context.Context, *Service) error) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if s.watch != nil {
		return run(parent, s)
	}
	if s.slots != nil {
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-parent.Done():
			return parent.Err()
		case <-s.lifetime.Done():
			return context.Canceled
		}
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	if s.lifetime != nil {
		stop := context.AfterFunc(s.lifetime, func() { cancel(context.Canceled) })
		defer stop()
	}
	timer := time.AfterFunc(stallTimeout, func() { cancel(ErrStalledStream) })
	defer timer.Stop()
	job := &Service{watch: timer, client: s.client, ssh: s.ssh}
	if s.ssh != nil {
		var err error
		job.client, err = openChannelClient(ctx, s.ssh, timer)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		}
		defer job.client.Close()
	} else {
		// A standalone pipe client already owns its entire transport.
		stop := context.AfterFunc(ctx, func() { _ = job.client.Close() })
		defer stop()
	}
	err := run(ctx, job)
	if err != nil && context.Cause(ctx) != nil {
		return context.Cause(ctx)
	}
	return err
}

// Waiting for the operator is not a stalled network request.
func (s *Service) ResolveConflict(ctx context.Context, resolve ConflictResolver, prompt ConflictPrompt) (ConflictAction, bool, error) {
	if s.watch != nil {
		s.watch.Stop()
		defer s.watch.Reset(stallTimeout)
	}
	return resolve(ctx, prompt)
}
