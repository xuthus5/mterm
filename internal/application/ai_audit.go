package application

import (
	"errors"
	"time"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

var ErrAuditUnavailable = errors.New("审计存储不可用")

// AuditService persists redacted audit rows and reports recent records.
type AuditService struct {
	repo       AIAuditRepository
	maxEntries int
}

func NewAuditService(repo AIAuditRepository) *AuditService {
	return &AuditService{repo: repo, maxEntries: model.MaxAIAuditEntries}
}

func (s *AuditService) configured() bool {
	return s != nil && s.repo != nil
}

// Put upserts one record and trims retention in the repository's transaction.
func (s *AuditService) Put(record model.AIAuditRecord, retentionDays int) error {
	if !s.configured() {
		return ErrAuditUnavailable
	}
	if record.ID == "" {
		record.ID = model.NewID("aud")
	}
	now := time.Now().UTC()
	if record.At.IsZero() {
		record.At = now
	} else {
		record.At = record.At.UTC()
	}
	if retentionDays < model.MinAIAuditRetentionDays || retentionDays > model.MaxAIAuditRetentionDays {
		retentionDays = model.DefaultAIAuditRetentionDays
	}
	maxEntries := s.maxEntries
	if maxEntries <= 0 {
		maxEntries = model.MaxAIAuditEntries
	}
	if err := s.repo.PutAudit(record, retentionDays, maxEntries, now); err != nil {
		return errors.Join(ErrAuditUnavailable, err)
	}
	return nil
}

// Recent returns newest-first audit rows bounded by limit.
func (s *AuditService) Recent(limit int) ([]model.AIAuditRecord, error) {
	if !s.configured() {
		return nil, ErrAuditUnavailable
	}
	return s.repo.AuditRecords(limit)
}

// RecordAuthFailure writes a redacted authentication-failure row. It never
// receives or stores the presented Authorization header.
func (s *AuditService) RecordAuthFailure(client ToolClient, path, code string, enabled bool, retentionDays int) {
	if !enabled || s == nil {
		return
	}
	record := model.AIAuditRecord{
		ID:               model.NewID("aud"),
		At:               time.Now().UTC(),
		Client:           client.Client,
		AuthMode:         client.AuthMode,
		Tool:             "http_request",
		Risk:             "-",
		TargetType:       "endpoint",
		TargetID:         path,
		Decision:         "deny",
		Status:           model.AuditStatusDenied,
		ErrorCode:        code,
		ArgumentsSummary: "{}",
	}
	_ = s.Put(record, retentionDays)
}

// RecordHighRiskConfirmation records an explicit anonymous/YOLO confirmation
// result without any secret material.
func (s *AuditService) RecordHighRiskConfirmation(kind string, confirmed bool, retentionDays int) error {
	result := "cancelled"
	status := model.AuditStatusDenied
	if confirmed {
		result = "confirmed"
		status = model.AuditStatusSuccess
	}
	record := model.AIAuditRecord{
		ID:               model.NewID("aud"),
		At:               time.Now().UTC(),
		Client:           "local-ui",
		AuthMode:         "local",
		Tool:             "settings.ai.confirm",
		Risk:             string(ai.RiskL3),
		TargetType:       "settings",
		TargetID:         "ai",
		ArgumentsSummary: ai.RedactSafe("kind=" + kind + " result=" + result),
		Decision:         result,
		Status:           status,
	}
	return s.Put(record, retentionDays)
}
