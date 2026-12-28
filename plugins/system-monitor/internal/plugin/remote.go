package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	pluginapi "mterm/pkg/pluginapi/v1"
)

type HostRemoteSampler struct {
	host *pluginapi.HostClient
}

func NewHostRemoteSampler(host *pluginapi.HostClient) *HostRemoteSampler {
	return &HostRemoteSampler{host: host}
}

func (s *HostRemoteSampler) Snapshot(ctx context.Context, sessionKey string) (pluginapi.SessionSystemSnapshot, error) {
	if s == nil || s.host == nil {
		return pluginapi.SessionSystemSnapshot{}, fmt.Errorf("host client unavailable")
	}
	raw, err := s.host.Call(ctx, pluginapi.HostMethodSessionSystemSnapshot, pluginapi.SessionSystemSnapshotRequest{SessionKey: sessionKey})
	if err != nil {
		return pluginapi.SessionSystemSnapshot{}, err
	}
	var snapshot pluginapi.SessionSystemSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return pluginapi.SessionSystemSnapshot{}, fmt.Errorf("invalid remote system snapshot")
	}
	return snapshot, nil
}

func isRemotePermissionDenied(err error) bool {
	var hostErr *pluginapi.HostCallError
	return errors.As(err, &hostErr) &&
		(hostErr.Reason == pluginapi.HostErrorReasonPermissionDenied || hostErr.Code == pluginapi.HostErrorCodePermissionDenied)
}
