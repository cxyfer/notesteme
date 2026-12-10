package store

import (
	"fmt"
	"slices"
	"time"
)

// Valid 回報 s 是否為合法的步驟狀態。
func (s StageStatus) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusWaiting, StatusAwaitingAgent,
		StatusBlocked, StatusDone, StatusSkipped, StatusFailed:
		return true
	}
	return false
}

// ValidStageStatus 回報 status 是否為合法的步驟狀態。
func ValidStageStatus(status StageStatus) bool {
	return status.Valid()
}

func checkStageStatus(status StageStatus) error {
	if !status.Valid() {
		return fmt.Errorf("store: 不合法的步驟狀態 %q", status)
	}
	return nil
}

// StagePending 建立等待排程的步驟狀態。
func StagePending() StageState { return StageState{Status: StatusPending} }

// StageDone 建立已完成的步驟狀態。
func StageDone() StageState { return StageState{Status: StatusDone} }

// StageSkipped 建立已略過的步驟狀態（不帶 message、actions、resume_on 與 log_excerpt，避免蓋掉提醒）。
func StageSkipped(reason string) StageState {
	return StageState{Status: StatusSkipped, BlockReason: reason}
}

// StageWaiting 建立稍後重試或等待批次的步驟狀態。
func StageWaiting(errClass, message string, notBefore *time.Time) StageState {
	return StageState{
		Status:     StatusWaiting,
		ErrorClass: errClass,
		Message:    message,
		NotBefore:  notBefore,
	}
}

// StageBlocked 建立需要使用者或條件恢復的步驟狀態。
func StageBlocked(reason, resumeOn, errClass, message string, actions []string, logExcerpt string) StageState {
	return StageState{
		Status:      StatusBlocked,
		BlockReason: reason,
		ResumeOn:    resumeOn,
		ErrorClass:  errClass,
		Message:     message,
		Actions:     slices.Clone(actions),
		LogExcerpt:  logExcerpt,
	}
}

// StageFailed 建立永久失敗的步驟狀態。
func StageFailed(errClass, message string, actions []string, logExcerpt string) StageState {
	return StageState{
		Status:     StatusFailed,
		ErrorClass: errClass,
		Message:    message,
		Actions:    slices.Clone(actions),
		LogExcerpt: logExcerpt,
	}
}

// Validate 檢查 StageState 的欄位組合是否符合領域不變量：
//   - Status 必須是已知的步驟狀態；
//   - ResumeOn 只能出現在 blocked；
//   - LogExcerpt 只能出現在 failed 或 blocked；
//   - BlockReason 只能出現在 skipped 或 blocked；
//   - skipped 狀態必須提供 block_reason：僅 cancelled 允許帶 actions（DEL-R1/R5 重試），僅 cancelled 與 too_long（DIG-R2）允許帶 message。
func (s StageState) Validate() error {
	if !ValidStageStatus(s.Status) {
		return fmt.Errorf("store: 不合法的步驟狀態 %q", s.Status)
	}
	if s.ResumeOn != "" && s.Status != StatusBlocked {
		return fmt.Errorf("store: resume_on 只允許在 blocked 狀態使用（目前 %s）", s.Status)
	}
	if s.LogExcerpt != "" && s.Status != StatusFailed && s.Status != StatusBlocked {
		return fmt.Errorf("store: log_excerpt 只允許在 failed 或 blocked 狀態使用（目前 %s）", s.Status)
	}
	switch s.Status {
	case StatusSkipped:
		if s.BlockReason == "" {
			return fmt.Errorf("store: skipped 狀態必須提供 block_reason")
		}
		if s.BlockReason != "cancelled" && len(s.Actions) > 0 {
			return fmt.Errorf("store: 非 cancelled 的 skipped 狀態不可帶 actions")
		}
		if s.BlockReason != "cancelled" && s.BlockReason != "too_long" && s.Message != "" {
			return fmt.Errorf("store: skipped（%s）不可帶 message", s.BlockReason)
		}
	case StatusBlocked:
		// blocked 允許帶 block_reason、resume_on、message、actions、log_excerpt
	case StatusPending, StatusRunning, StatusWaiting, StatusAwaitingAgent, StatusDone, StatusFailed:
		if s.BlockReason != "" {
			return fmt.Errorf("store: %s 狀態不可帶 block_reason %q", s.Status, s.BlockReason)
		}
	}
	return nil
}
