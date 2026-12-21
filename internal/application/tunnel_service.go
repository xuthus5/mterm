package application

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	domaintunnel "mterm/internal/domain/tunnel"
)

type tunnelManagerBinding struct {
	manager   TunnelManager
	transport SSHTransport
}

// TunnelService owns runtime tunnel managers keyed by pane session. Saved
// profiles are handled by TunnelProfileService; this service only owns live
// forwarding listeners and their SSH transport binding.
type TunnelService struct {
	port        TunnelPort
	connections *ConnectionManager

	mu       sync.Mutex
	managers map[string]*tunnelManagerBinding
}

func NewTunnelService(port TunnelPort, connections *ConnectionManager) *TunnelService {
	return &TunnelService{port: port, connections: connections, managers: map[string]*tunnelManagerBinding{}}
}

func (s *TunnelService) currentTransport(key string) SSHTransport {
	if s == nil || s.connections == nil {
		return nil
	}
	return s.connections.Transport(key)
}

func (s *TunnelService) takeBinding(key string, expected *tunnelManagerBinding) *tunnelManagerBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding := s.managers[key]
	if binding == nil || (expected != nil && binding != expected) {
		return nil
	}
	delete(s.managers, key)
	return binding
}

func (s *TunnelService) managerFor(key string) (TunnelManager, error) {
	if s == nil || s.port == nil || s.connections == nil {
		return nil, errors.New("隧道服务未配置")
	}
	for {
		transport := s.currentTransport(key)
		if transport == nil {
			if binding := s.takeBinding(key, nil); binding != nil {
				_ = binding.manager.Close()
			}
			return nil, errors.New("当前会话没有可用的 SSH 连接")
		}
		s.mu.Lock()
		binding := s.managers[key]
		if binding != nil && sameValue(binding.transport, transport) {
			mgr := binding.manager
			s.mu.Unlock()
			return mgr, nil
		}
		if binding != nil {
			delete(s.managers, key)
		}
		s.mu.Unlock()
		if binding != nil {
			_ = binding.manager.Close()
		}
		mgr, err := s.port.NewManager(transport)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if existing := s.managers[key]; existing != nil {
			s.mu.Unlock()
			_ = mgr.Close()
			if sameValue(existing.transport, transport) {
				return existing.manager, nil
			}
			continue
		}
		s.managers[key] = &tunnelManagerBinding{manager: mgr, transport: transport}
		s.mu.Unlock()
		return mgr, nil
	}
}

func (s *TunnelService) Start(ctx context.Context, key string, cfg TunnelConfig) (TunnelSnapshot, error) {
	if cfg.ID == "" {
		cfg.ID = fmt.Sprintf("t-%s-%d", key, time.Now().UnixNano())
	}
	mgr, err := s.managerFor(key)
	if err != nil {
		return TunnelSnapshot{}, err
	}
	if err := rejectDuplicateTunnel(mgr, cfg); err != nil {
		return TunnelSnapshot{}, err
	}
	return mgr.Start(ctx, cfg)
}

func rejectDuplicateTunnel(mgr TunnelManager, cfg TunnelConfig) error {
	desiredHost := strings.TrimSpace(strings.Trim(cfg.ListenHost, "[]"))
	if desiredHost == "" {
		desiredHost = "127.0.0.1"
	}
	desired := fmt.Sprintf("%s|%s|%d", domaintunnel.ListenerClass(cfg.Protocol),
		strings.ToLower(desiredHost), cfg.ListenPort)
	for _, snapshot := range mgr.Snapshots() {
		if snapshot.ID == cfg.ID {
			return fmt.Errorf("隧道 ID %q 已存在", cfg.ID)
		}
		if snapshot.State != "running" {
			continue
		}
		host, portText, err := net.SplitHostPort(snapshot.Listen)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portText)
		if err != nil {
			continue
		}
		existing := fmt.Sprintf("%s|%s|%d", domaintunnel.ListenerClass(snapshot.Protocol),
			strings.ToLower(strings.Trim(host, "[]")), port)
		if existing == desired {
			return fmt.Errorf("监听地址 %s 已被运行中的隧道占用", snapshot.Listen)
		}
	}
	return nil
}

// Stop closes and removes every tunnel owned by one pane session.
func (s *TunnelService) Stop(key string) error {
	if s == nil {
		return nil
	}
	binding := s.takeBinding(key, nil)
	if binding == nil {
		return nil
	}
	return binding.manager.Close()
}

// StopTunnel stops one active tunnel and removes it from the manager so the
// same profile ID can be started again later.
func (s *TunnelService) StopTunnel(key, id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	binding := s.managers[key]
	s.mu.Unlock()
	if binding == nil {
		return nil
	}
	transport := s.currentTransport(key)
	if transport == nil || !sameValue(binding.transport, transport) {
		if taken := s.takeBinding(key, binding); taken != nil {
			_ = taken.manager.Close()
		}
		return nil
	}
	err := binding.manager.Stop(id)
	if len(binding.manager.Snapshots()) == 0 {
		if taken := s.takeBinding(key, binding); taken != nil {
			_ = taken.manager.Close()
		}
	}
	return err
}

// StopByIdentifier stops the first live tunnel matching a tunnel ID or
// profile ID across every pane manager. It is used by application-level MCP
// stop_tunnel, which has no current-pane concept.
func (s *TunnelService) StopByIdentifier(identifier string) (bool, error) {
	if s == nil || strings.TrimSpace(identifier) == "" {
		return false, nil
	}
	s.mu.Lock()
	bindings := make(map[string]*tunnelManagerBinding, len(s.managers))
	for key, binding := range s.managers {
		bindings[key] = binding
	}
	s.mu.Unlock()
	found := false
	var stopErr error
	for key, binding := range bindings {
		var matched string
		for _, snapshot := range binding.manager.Snapshots() {
			if snapshot.ID == identifier || snapshot.ProfileID == identifier {
				matched = snapshot.ID
				break
			}
		}
		if matched == "" {
			continue
		}
		found = true
		if err := binding.manager.Stop(matched); err != nil && stopErr == nil {
			stopErr = err
		}
		if len(binding.manager.Snapshots()) == 0 {
			if taken := s.takeBinding(key, binding); taken != nil {
				if err := taken.manager.Close(); err != nil && stopErr == nil {
					stopErr = err
				}
			}
		}
	}
	return found, stopErr
}

func (s *TunnelService) Snapshots(key string) []TunnelSnapshot {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	binding := s.managers[key]
	s.mu.Unlock()
	if binding == nil {
		return nil
	}
	transport := s.currentTransport(key)
	if transport == nil || !sameValue(binding.transport, transport) {
		if taken := s.takeBinding(key, binding); taken != nil {
			_ = taken.manager.Close()
		}
		return nil
	}
	return binding.manager.Snapshots()
}

// AllSnapshots returns active tunnel observations grouped by pane key.
func (s *TunnelService) AllSnapshots() map[string][]TunnelSnapshot {
	out := map[string][]TunnelSnapshot{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	keys := make([]string, 0, len(s.managers))
	for key := range s.managers {
		keys = append(keys, key)
	}
	s.mu.Unlock()
	for _, key := range keys {
		if snaps := s.Snapshots(key); len(snaps) > 0 {
			out[key] = snaps
		}
	}
	return out
}

func (s *TunnelService) CloseAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	managers := s.managers
	s.managers = map[string]*tunnelManagerBinding{}
	s.mu.Unlock()
	for _, binding := range managers {
		_ = binding.manager.Close()
	}
}
