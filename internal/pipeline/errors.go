package pipeline

import (
	"errors"

	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/netguard"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/store"
)

// 領域層轉出的底層哨兵錯誤，讓 API 層直接針對 pipeline 語意判斷而不耦合底層套件。
var (
	// ErrNotFound 表示目標資源（影音、任務、頻道、候選詞等）不存在。
	ErrNotFound = store.ErrNotFound
	// ErrNotMedia 表示檔案不含可辨識的音訊或視訊串流。
	ErrNotMedia = media.ErrNotMedia
	// ErrPathOutsideRoots 表示路徑超出允許的 inbox 與 media_roots 邊界（GRD-R7）。
	ErrPathOutsideRoots = pathguard.ErrOutsideRoots
)

// 使用者看得到的錯誤（API 對應成 4xx／501）。
var (
	// ErrUnrecognizedURL：ING-R1。
	ErrUnrecognizedURL = errors.New("無法辨識這個網址。目前支援 YouTube、Bilibili、Podcast RSS 與本機檔案。")
	// ErrChannel：ING-R5。
	ErrChannel = errors.New("這是頻道。要追蹤新內容，請建立訂閱。")

	// 處理方案（PRF）錯誤；ErrPromptNotFound 與 ErrPromptVersionNotFound 定義於 internal/profile。
	ErrProfileNotFound = errors.New("找不到這個處理方案。")
	ErrProfileExists   = errors.New("已經有同名的處理方案。")
	ErrBuiltinProfile  = errors.New("內建的處理方案不能刪除。")
)

// 資源被別處引用而不能刪除時的 InUseError.Code（API 回 409，錯誤碼就是 Code）。
const (
	CodeProfileInUse = "profile_in_use"
	CodePromptInUse  = "prompt_in_use"
)

// InUseError 表示資源還被引用，不能刪除（409）。UsedBy 列出引用它的對象（處理方案名稱、"default_profile" 等）。
type InUseError struct {
	Code   string
	UsedBy []string
}

func (e *InUseError) Error() string {
	switch e.Code {
	case CodePromptInUse:
		return "這個 prompt 還在使用中，不能刪除。"
	case CodeProfileInUse:
		return "這個處理方案還在使用中，不能刪除。"
	}
	return "這個項目還在使用中，不能刪除。"
}

// NotImplementedError 表示功能屬於之後的切片（501）。
type NotImplementedError struct{ What string }

func (e *NotImplementedError) Error() string { return "這個功能尚未實作：" + e.What + "。" }

// UpstreamError 表示外部工具或服務失敗，使用者稍後重試或處理環境之後可能成功（502）。
// Msg 是給使用者看的訊息；Err 是原始錯誤（只寫進 log，不回傳給 client）。
type UpstreamError struct {
	Msg string
	Err error
}

func (e *UpstreamError) Error() string { return e.Msg }
func (e *UpstreamError) Unwrap() error { return e.Err }

// PolicyKind 分類對外請求被防護擋下的原因，供上層 API 對應錯誤碼而不直接依賴 netguard。
type PolicyKind string

const (
	PolicyBlockedAddress    PolicyKind = "blocked_address"
	PolicyTooManyRedirects  PolicyKind = "too_many_redirects"
	PolicyResponseTooLarge  PolicyKind = "response_too_large"
	PolicyUnsupportedScheme PolicyKind = "unsupported_scheme"
)

// PolicyError 是對外請求被防護擋下（GRD-R1、R2、R4、R5）：Msg 是給使用者看的訊息（netguard.PolicyMessage），
// Err 是原始錯誤；上層可透過 Kind() 取得分類。
type PolicyError struct {
	Msg string
	Err error
}

func (e *PolicyError) Error() string { return e.Msg }
func (e *PolicyError) Unwrap() error { return e.Err }

// Kind 回傳防護擋下的原因分類。
func (e *PolicyError) Kind() PolicyKind {
	switch {
	case errors.Is(e.Err, netguard.ErrTooManyRedirects):
		return PolicyTooManyRedirects
	case errors.Is(e.Err, netguard.ErrTooLarge):
		return PolicyResponseTooLarge
	case errors.Is(e.Err, netguard.ErrUnsupportedScheme):
		return PolicyUnsupportedScheme
	default:
		return PolicyBlockedAddress
	}
}

// asPolicyError 在 err 是防護造成的錯誤時回傳 *PolicyError，否則回傳 nil。
func asPolicyError(err error) *PolicyError {
	if msg, ok := netguard.PolicyMessage(err); ok {
		return &PolicyError{Msg: msg, Err: err}
	}
	return nil
}
