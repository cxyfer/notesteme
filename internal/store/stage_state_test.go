package store

import (
	"testing"
	"time"
)

func TestStageStateConstructorsAreValid(t *testing.T) {
	soon := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		state StageState
	}{
		{"pending", StagePending()},
		{"done", StageDone()},
		{"skipped", StageSkipped("off")},
		{"skipped_cancelled_with_msg", StageState{Status: StatusSkipped, BlockReason: "cancelled", Message: "已取消。"}},
		{"skipped_cancelled_trashed_with_retry", StageState{Status: StatusSkipped, BlockReason: "cancelled", Message: "已取消。", Actions: []string{"重試"}}},
		{"skipped_too_long_with_msg", StageState{Status: StatusSkipped, BlockReason: "too_long", Message: "片長超過摘要上限。"}},
		{"waiting", StageWaiting("retryable", "retrying", &soon)},
		{"blocked", StageBlocked("needs_action", "cookie:youtube", "needs_action", "need cookie", []string{"upload_cookie"}, "last line")},
		{"failed", StageFailed("permanent", "bad input", []string{"rerun"}, "err line")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.state.Validate(); err != nil {
				t.Fatalf("建構子 %s 應通過 Validate()：%v", tc.name, err)
			}
		})
	}
}

func TestStageStateValidateRejectsIllegalStates(t *testing.T) {
	cases := []struct {
		name  string
		state StageState
	}{
		{"unknown status", StageState{Status: "bogus"}},
		{"resume_on on done", StageState{Status: StatusDone, ResumeOn: "cookie:youtube"}},
		{"log_excerpt on running", StageState{Status: StatusRunning, LogExcerpt: "oops"}},
		{"skipped without reason", StageState{Status: StatusSkipped}},
		{"skipped non-cancelled with message", StageState{Status: StatusSkipped, BlockReason: "off", Message: "noise"}},
		{"skipped non-cancelled with actions", StageState{Status: StatusSkipped, BlockReason: "off", Actions: []string{"重試"}}},
		{"done with block_reason", StageState{Status: StatusDone, BlockReason: "off"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.state.Validate(); err == nil {
				t.Fatalf("非法狀態 %s 應被 Validate() 拒絕", tc.name)
			}
		})
	}
}
