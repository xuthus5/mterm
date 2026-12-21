package ai

import (
	"strings"

	"mterm/internal/domain/model"
)

// Decide applies the policy matrix:
//   - readonly: L0/L1 allowed; L2/L3 denied.
//   - approval: L0/L1 allowed; L2/L3 require per-call approval.
//   - yolo: every classified exposed tool is allowed.
//
// Unknown policy modes and unclassified risk levels always fail closed.
func Decide(policy string, risk RiskLevel) PolicyOutcome {
	if !ValidRisk(risk) {
		return PolicyDeny
	}
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case model.AIPolicyReadOnly:
		if risk == RiskL0 || risk == RiskL1 {
			return PolicyAllow
		}
		return PolicyDeny
	case model.AIPolicyApproval:
		if risk == RiskL0 || risk == RiskL1 {
			return PolicyAllow
		}
		return PolicyApproval
	case model.AIPolicyYOLO:
		return PolicyAllow
	default:
		return PolicyDeny
	}
}
