// Package cost 是內建計價表與花費估算用到的單價。
//
// 這裡的價格是內建預設值，跟著程式發布，不是即時價格：provider 調價後內容會過期，
// 要依各 provider 的公開價格定期確認，並更新 PricesAsOf。
// 使用者自訂的單價（price_overrides，COST-03）由 Service.Lookup 先查；這裡的 Lookup 只查內建計價表。
package cost

// PricesAsOf 是內建計價表最後一次對照 provider 公開價格的日期（YYYY-MM-DD）。
const PricesAsOf = "2026-12-04"

// Unit 是計價與成本帳本的單位分類（COST-R1、COST-R12）。
type Unit string

// Valid 回報 u 是否為合法的計價或帳本單位。
func (u Unit) Valid() bool {
	switch u {
	case UnitTokens, UnitCredit, UnitAudioHour, UnitInputMTok, UnitOutputMTok:
		return true
	default:
		return false
	}
}

// ValidPriceUnit 回報 u 是否為單價表合法的計價單位（不含帳本彙總用的 tokens）。
func (u Unit) ValidPriceUnit() bool {
	switch u {
	case UnitInputMTok, UnitOutputMTok, UnitAudioHour, UnitCredit:
		return true
	case UnitTokens:
		return false
	default:
		return false
	}
}

// UnitAudioHour 是以音訊長度（小時）計價的單位。
const UnitAudioHour Unit = "audio_hour"

// UnitInputMTok、UnitOutputMTok 是以每百萬輸入、輸出 token 計價的單位（LLM）。
const (
	UnitInputMTok  Unit = "input_mtok"
	UnitOutputMTok Unit = "output_mtok"
)

// Price 是一個 provider 的某個 model 在某種單位下的單價。
type Price struct {
	Provider   string
	Model      string
	Unit       Unit
	USDPerUnit float64
}

// builtin 是內建計價表。
var builtin = []Price{
	{Provider: "groq", Model: "whisper-large-v3-turbo", Unit: UnitAudioHour, USDPerUnit: 0.04},
	{Provider: "groq", Model: "whisper-large-v3", Unit: UnitAudioHour, USDPerUnit: 0.111},
	{Provider: "openai", Model: "whisper-1", Unit: UnitAudioHour, USDPerUnit: 0.36},
	{Provider: "mistral", Model: "voxtral-mini-transcribe-3", Unit: UnitAudioHour, USDPerUnit: 0.18},
}

// Lookup 查詢內建單價；表中沒有（未知的 model 或單位）時 ok 為 false。
func Lookup(provider, model string, unit Unit) (Price, bool) {
	for _, p := range builtin {
		if p.Provider == provider && p.Model == model && p.Unit == unit {
			return p, true
		}
	}
	return Price{}, false
}

// EstimateLLM 以內建計價表估算一次 LLM 呼叫的花費（美元）：輸入與輸出 token 各自的單價。
// 計價表沒有這個 provider／model 的輸入或輸出單價時 ok 為 false，呼叫端回報「未知」（null），不自己編價格。
func EstimateLLM(provider, model string, inputTokens, outputTokens int) (usd float64, ok bool) {
	in, okIn := Lookup(provider, model, UnitInputMTok)
	out, okOut := Lookup(provider, model, UnitOutputMTok)
	if !okIn || !okOut {
		return 0, false
	}
	return (float64(inputTokens)*in.USDPerUnit + float64(outputTokens)*out.USDPerUnit) / 1e6, true
}
