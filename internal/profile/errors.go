package profile

import (
	"errors"
	"fmt"

	"github.com/cxyfer/notesteme/internal/validate"
)

// Prompt 查無資料時的錯誤（供 PromptResolver 與 schema 驗證共用）。
var (
	ErrPromptNotFound        = errors.New("找不到這個 prompt。")
	ErrPromptVersionNotFound = errors.New("找不到這個 prompt 的指定版本。")
)

// InvalidError 是請求或設定內容不正確（422）。
// Fields 不是空的時，API 把它放進回應的 errors（路徑依固定順序，D9）；Msg 是第一個錯誤的說明。
type InvalidError struct {
	Msg    string
	Fields []validate.FieldError
}

func (e *InvalidError) Error() string { return e.Msg }

// InvalidFields 由欄位錯誤組出 *InvalidError；Msg 是第一個錯誤的「路徑：說明」。
func InvalidFields(fs []validate.FieldError) *InvalidError {
	msg := "請求內容不正確。"
	if len(fs) > 0 {
		msg = fs[0].Path + "：" + fs[0].Message
	}
	return &InvalidError{Msg: msg, Fields: fs}
}

// Invalidf 建立不含欄位列表的 *InvalidError。
func Invalidf(format string, a ...any) *InvalidError {
	return &InvalidError{Msg: fmt.Sprintf(format, a...)}
}
