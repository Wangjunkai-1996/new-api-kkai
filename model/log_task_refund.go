package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// The billing transaction credits the funding source, clears quota and stores
// the refunded state together. A failed generation alone can still owe money.
func fullyRefundedTasks(db *gorm.DB) *gorm.DB {
	state := "json_extract(tasks.private_data, '$.billing_state')"
	switch common.MainDatabaseType() {
	case common.DatabaseTypePostgreSQL:
		state = "(tasks.private_data::json ->> 'billing_state')"
	case common.DatabaseTypeMySQL:
		state = "JSON_UNQUOTE(JSON_EXTRACT(tasks.private_data, '$.billing_state'))"
	}
	return db.Model(&Task{}).Where("tasks.tenant_id = ? AND tasks.quota = 0 AND "+state+" = ?", PlatformTenantID, TaskBillingStateRefunded)
}

func projectTaskLogRefunds(logs []*Log) error {
	type submitIdentity struct {
		TaskID string
		UserID int
	}
	// CompleteTaskAccountingLog uses the public task ID as the submit row's
	// request ID, including old rows that have no other.task_id metadata.
	pending := make(map[submitIdentity][]*Log)
	var taskIDs []string
	for _, entry := range logs {
		if entry.TenantID != PlatformTenantID || entry.Type != LogTypeConsume || entry.Quota <= 0 || !strings.HasPrefix(entry.RequestId, "task_") {
			continue
		}
		identity := submitIdentity{entry.RequestId, entry.UserId}
		pending[identity] = append(pending[identity], entry)
		taskIDs = append(taskIDs, entry.RequestId)
	}
	if len(taskIDs) == 0 {
		return nil
	}
	// LOG_DB may be separate. Resolve only the IDs on this page on the primary.
	var refunded []submitIdentity
	if err := fullyRefundedTasks(DB).Select("task_id", "user_id").
		Where("tasks.task_id IN ?", taskIDs).Find(&refunded).Error; err != nil {
		return err
	}
	for _, identity := range refunded {
		for _, entry := range pending[identity] {
			entry.TaskRefundedQuota = entry.Quota
		}
	}
	return nil
}
