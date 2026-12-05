package api

import (
	"context"
	"maps"

	"github.com/valminhq/valmin/internal/api/middleware"
	"github.com/valminhq/valmin/internal/store"
)

// clientIP is the caller's address for an audit entry, empty when the context carries none.
func clientIP(ctx context.Context) string {
	addr := middleware.ClientIPFrom(ctx)
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
}

// jobAudit builds the entry a job Spec carries. A job nobody requested (userID empty: the
// scheduler, crash recovery) is not a privileged action and gets none.
func jobAudit(ctx context.Context, userID, instanceID string, action store.AuditAction, detail any) *store.AuditEntry {
	if userID == "" {
		return nil
	}
	return &store.AuditEntry{
		UserID: userID, InstanceID: instanceID, Action: action,
		Detail: store.AuditDetail(detail), IP: clientIP(ctx),
	}
}

// panelAudit is the entry of a panel-wide change: panel.settings, with op naming what changed and
// extra adding fields to the detail.
func panelAudit(ctx context.Context, userID string, op store.AuditOperation, extra map[string]any) *store.AuditEntry {
	detail := map[string]any{"operation": op}
	maps.Copy(detail, extra)
	return &store.AuditEntry{
		UserID: userID, Action: store.AuditPanelSettings, Detail: store.AuditDetail(detail), IP: clientIP(ctx),
	}
}

// change is one field of a settings diff, as recorded in audit detail. Secret fields carry no
// values: only the fact that they changed.
type change struct {
	Field  string `json:"field"`
	From   any    `json:"from,omitempty"`
	To     any    `json:"to,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}
