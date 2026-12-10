// Package invariant 提供可執行的執行期契約不變量檢查（Layer 5）。
//
// 行為原則：
//   - 在測試（testing.Testing()）或使用 -tags=invariant_panic 編譯時，違反不變量會立即 panic，
//     讓單元、屬性、BDD 與故障注入測試在第一時間暴露破壞不變量的路徑；
//   - 在一般正式環境編譯時，記錄高嚴重度結構化 slog.ErrorContext 事件（含 invariant_code），
//     保留現場脈絡而不讓整個伺服器崩潰。
package invariant

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
)

// Strict 回報目前是否處於嚴格模式（測試執行中或以 -tags=invariant_panic 編譯）。
// 呼叫端可用它決定是否啟用僅限測試／驗證期的高成本檢查（例如鎖序追蹤），讓正式環境維持零開銷。
func Strict() bool {
	return strictBuild || testing.Testing()
}

// Check 驗證 cond 必須成立；否則在嚴格模式下 panic，正式環境寫入結構化錯誤日誌。
func Check(ctx context.Context, cond bool, code, msg string, attrs ...any) {
	if cond {
		return
	}
	report(ctx, code, msg, attrs...)
}

// CheckErr 驗證 err 必須為 nil；否則視為違反不變量。
func CheckErr(ctx context.Context, err error, code string, attrs ...any) {
	if err == nil {
		return
	}
	report(ctx, code, err.Error(), attrs...)
}

func report(ctx context.Context, code, msg string, attrs ...any) {
	if strictBuild || testing.Testing() {
		panic(fmt.Sprintf("invariant violation [%s]: %s (%v)", code, msg, attrs))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	args := make([]any, 0, len(attrs)+4)
	args = append(args, "invariant_code", code, "invariant_msg", msg)
	args = append(args, attrs...)
	slog.ErrorContext(ctx, "runtime invariant violation", args...)
}
