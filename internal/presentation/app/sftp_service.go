package app

import (
	"errors"

	"mterm/internal/application"
	"mterm/internal/platform/pane"
)

func (a *app) newTransferPlanSnapshot(panel *filePanel) (*application.TransferPlanSnapshot, error) {
	if a.services == nil || a.services.Transfer == nil {
		return nil, errors.New(uiT218)
	}
	tabKey, _ := pane.Parse(panel.key)
	host, _ := a.hostByKey(tabKey)
	return a.services.Transfer.NewPlanSnapshot(panel.key, tabKey, host)
}

func (a *app) maxConcurrentFileTransfers() int {
	if a.services != nil && a.services.Transfer != nil {
		return a.services.Transfer.MaxConcurrentFiles()
	}
	return 4
}

func (a *app) scheduleFileTransfers() {
	if len(a.fileTransfers) == 0 {
		return
	}
	if a.services == nil || a.services.Transfer == nil {
		return
	}
	items := make([]application.TransferScheduleItem, 0, len(a.fileTransfers))
	byID := make(map[string]*fileTransfer, len(a.fileTransfers))
	for _, tr := range a.fileTransfers {
		if tr == nil {
			continue
		}
		items = append(items, application.TransferScheduleItem{
			ID: tr.id, State: tr.state, Ended: !tr.endedAt.IsZero(), HasTask: tr.task != nil,
		})
		byID[tr.id] = tr
	}
	for _, id := range a.services.Transfer.PendingStarts(items, a.maxConcurrentFileTransfers()) {
		if tr := byID[id]; tr != nil {
			a.startFileTransfer(tr)
		}
	}
}
