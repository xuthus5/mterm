package tunnel

import (
	"context"
	"errors"

	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
)

// Adapter implements application.TunnelPort.
type Adapter struct{}

var _ application.TunnelPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) NewManager(transport application.SSHTransport) (application.TunnelManager, error) {
	raw, ok := transport.(interface{ RawClient() *ssh.Client })
	if !ok || raw.RawClient() == nil {
		return nil, errors.New("缺少 SSH 传输通道")
	}
	return &managerAdapter{manager: NewManager(raw.RawClient(), nil)}, nil
}

type managerAdapter struct {
	manager *Manager
}

func (m *managerAdapter) Start(ctx context.Context, cfg application.TunnelConfig) (application.TunnelSnapshot, error) {
	protocol := Protocol(cfg.Protocol)
	tunnel, err := m.manager.Start(ctx, Config{
		ID: cfg.ID, ProfileID: cfg.ProfileID, Name: cfg.Name, Protocol: protocol,
		ListenHost: cfg.ListenHost, ListenPort: cfg.ListenPort,
		TargetHost: cfg.TargetHost, TargetPort: cfg.TargetPort, ConfirmExposed: cfg.ConfirmExposed,
	})
	if err != nil {
		if tunnel != nil {
			return snapshotToApplication(tunnel.Snapshot()), err
		}
		return application.TunnelSnapshot{}, err
	}
	return snapshotToApplication(tunnel.Snapshot()), nil
}

func (m *managerAdapter) Stop(id string) error { return m.manager.Remove(id) }

func (m *managerAdapter) Close() error { return m.manager.Close() }

func (m *managerAdapter) Snapshots() []application.TunnelSnapshot {
	items := m.manager.Snapshots()
	out := make([]application.TunnelSnapshot, 0, len(items))
	for _, item := range items {
		out = append(out, snapshotToApplication(item))
	}
	return out
}

func snapshotToApplication(snapshot Snapshot) application.TunnelSnapshot {
	return application.TunnelSnapshot{
		ID: snapshot.ID, ProfileID: snapshot.ProfileID, Name: snapshot.Name,
		Protocol: string(snapshot.Protocol), Listen: snapshot.Listen,
		Target: snapshot.Target, State: string(snapshot.State), Error: snapshot.Error, Conns: snapshot.Conns,
	}
}
