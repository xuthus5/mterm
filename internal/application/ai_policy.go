package application

import (
	"crypto/sha256"
	"sync"

	"mterm/internal/domain/ai"
)

type sessionGrant struct {
	client   string
	conn     string
	tool     string
	target   string
	argsHash [32]byte
}

// PolicyService evaluates the policy matrix and owns in-memory session
// approvals granted for "allow for this run". Grants are never persisted.
type PolicyService struct {
	mu     sync.Mutex
	grants map[sessionGrant]struct{}
}

func NewPolicyService() *PolicyService {
	return &PolicyService{grants: map[sessionGrant]struct{}{}}
}

// Decide evaluates the current policy for a registered tool. Unknown,
// hard-denied or unclassified tools always fail closed.
func (s *PolicyService) Decide(policy, tool string, risk ai.RiskLevel) ai.PolicyOutcome {
	if ai.IsHardDenied(tool) || !ai.ValidRisk(risk) {
		return ai.PolicyDeny
	}
	if _, ok := ai.Lookup(tool); !ok {
		return ai.PolicyDeny
	}
	return ai.Decide(policy, risk)
}

func argsDigest(canonical string) [32]byte {
	return sha256.Sum256([]byte(canonical))
}

// AllowSession remembers one strict approval grant for the rest of this
// application run.
func (s *PolicyService) AllowSession(client, conn, tool, target, canonicalArgs string) {
	if s == nil {
		return
	}
	grant := sessionGrant{
		client: client, conn: conn, tool: tool, target: target,
		argsHash: argsDigest(canonicalArgs),
	}
	s.mu.Lock()
	if s.grants == nil {
		s.grants = map[sessionGrant]struct{}{}
	}
	s.grants[grant] = struct{}{}
	s.mu.Unlock()
}

// HasSessionGrant reports whether the exact client, connection, tool, target
// and canonical arguments already have a run-scoped grant.
func (s *PolicyService) HasSessionGrant(client, conn, tool, target, canonicalArgs string) bool {
	if s == nil {
		return false
	}
	grant := sessionGrant{
		client: client, conn: conn, tool: tool, target: target,
		argsHash: argsDigest(canonicalArgs),
	}
	s.mu.Lock()
	_, ok := s.grants[grant]
	s.mu.Unlock()
	return ok
}

// ClearAll invalidates every in-memory session approval.
func (s *PolicyService) ClearAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.grants = map[sessionGrant]struct{}{}
	s.mu.Unlock()
}

// ClearConnection invalidates all grants belonging to one client connection.
func (s *PolicyService) ClearConnection(conn string) {
	if s == nil || conn == "" {
		return
	}
	s.mu.Lock()
	for grant := range s.grants {
		if grant.conn == conn {
			delete(s.grants, grant)
		}
	}
	s.mu.Unlock()
}

// GrantCount returns the number of live session grants (diagnostics/tests).
func (s *PolicyService) GrantCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.grants)
}
