package profile

import (
	"context"
	"slices"
)

// ProviderCatalog 回答「這個 LLM provider 存在嗎」（PRF-R4 引用不存在的 provider，決策 D10）。
type ProviderCatalog interface {
	HasLLMProvider(id string) bool
}

// builtinProviderIDs 是內建的 LLM provider（LLM 待決問題 L6；gemini 是 M3 的 GEM-R1）。
var builtinProviderIDs = []string{"anthropic", "openai", "gemini"}

// BuiltinProviders 是只含內建 provider 的目錄：anthropic、openai、gemini。
type BuiltinProviders struct{}

// HasLLMProvider 實作 ProviderCatalog。
func (BuiltinProviders) HasLLMProvider(id string) bool {
	return slices.Contains(builtinProviderIDs, id)
}

// ProviderTypes 是 ProviderCatalog 可以額外實作的介面：回傳 provider 的 type（anthropic、openai、gemini）。
// 用於 GEM-R1（engine: gemini 需要 type 為 gemini 的 provider）；沒有實作時略過這項檢查。
type ProviderTypes interface {
	LLMProviderType(id string) (string, bool)
}

// OutputCatalog 回答設定檔定義的 vault 與 hook 存不存在（VAULT-R1、R10）：兩者只能寫在設定檔，處理方案只能引用 id。
type OutputCatalog interface {
	HasVault(id string) bool
	HasHook(id string) bool
}

// PromptResolver 解析 prompt 引用（"<id>"、"<id>@default"、"<id>@<N>"，決策 D11）。
type PromptResolver interface {
	// ResolvePrompt 回傳引用實際指到的版本。錯誤：ErrPromptNotFound、ErrPromptVersionNotFound、
	// 引用格式錯誤時是 *InvalidError。
	ResolvePrompt(ctx context.Context, ref string) (ResolvedPrompt, error)
}

// ResolvedPrompt 是解析後的 prompt：Kind 用來檢查與步驟相符，Version、SHA256 寫進快照。
type ResolvedPrompt struct {
	ID      string
	Kind    string
	Version int
	SHA256  string
	Body    string
}
