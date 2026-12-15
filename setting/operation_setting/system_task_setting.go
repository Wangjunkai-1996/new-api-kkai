package operation_setting

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const SystemTaskRetentionDaysOptionKey = "system_task_setting.retention_days"
const MaxSystemTaskRetentionDays = 36500

// SystemTaskSetting controls the history of system tasks.
type SystemTaskSetting struct {
	// KKAI retains existing history until an administrator explicitly sets
	// a positive retention period. Zero disables cleanup.
	RetentionDays int `json:"retention_days"`
}

var systemTaskSetting SystemTaskSetting

func init() {
	config.GlobalConfig.Register("system_task_setting", &systemTaskSetting)
}

func GetSystemTaskSetting() *SystemTaskSetting {
	return &systemTaskSetting
}

func ParseSystemTaskRetentionDays(value string) (int, error) {
	days, err := strconv.Atoi(value)
	if err != nil || days < 0 || days > MaxSystemTaskRetentionDays {
		return 0, common.NewMessage("Set system task retention to 1–36500 days or 0 to disable cleanup")
	}
	return days, nil
}
