package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

// ActionRequester submits an external action to the host approval/audit
// pipeline. P0 has no mutation UI; future P1 cluster mutations must pass
// through RequestMutationApproval before calling the cluster API and must never
// automatically retry after a denial or failure.
type ActionRequester func(context.Context, pluginapi.ActionRequest) (pluginapi.ActionLease, error)

func RequestMutationApproval(ctx context.Context, action, summary string, parameters json.RawMessage, requester ActionRequester) (pluginapi.ActionLease, error) {
	action = strings.TrimSpace(action)
	summary = strings.TrimSpace(summary)
	if action == "" || summary == "" || requester == nil {
		return pluginapi.ActionLease{}, errors.New("mutation approval request is incomplete")
	}
	if len(parameters) > 64<<10 || (len(parameters) > 0 && !json.Valid(parameters)) {
		return pluginapi.ActionLease{}, errors.New("mutation parameters are invalid")
	}
	lease, err := requester(ctx, pluginapi.ActionRequest{Action: action, Summary: summary, Parameters: parameters})
	if err != nil {
		return pluginapi.ActionLease{}, err
	}
	if strings.TrimSpace(lease.ID) == "" || strings.TrimSpace(lease.ExpiresAt) == "" {
		return pluginapi.ActionLease{}, errors.New("mutation approval returned an invalid lease")
	}
	expires, err := time.Parse(time.RFC3339, lease.ExpiresAt)
	if err != nil || !expires.After(time.Now().UTC()) || expires.After(time.Now().UTC().Add(10*time.Minute)) {
		return pluginapi.ActionLease{}, errors.New("mutation approval lease is expired or invalid")
	}
	return lease, nil
}
