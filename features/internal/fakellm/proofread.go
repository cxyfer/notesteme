package fakellm

import (
	"encoding/json"
	"errors"
)

func init() {
	RegisterGenerator("proofread_echo", Generator{Run: runProofreadEcho})
}

// runProofreadEcho 回傳 {"cues": [{"i", "reflection", "text"}]}，text 原樣沿用輸入的 draft，
// 供驗收場景的 proofread 步驟使用。
func runProofreadEcho(in GeneratorInput, _ json.RawMessage) (any, error) {
	if !in.HasData {
		return nil, errors.New("proofread_echo 需要請求帶有 <transcript_data> 區塊")
	}
	cues := make([]map[string]any, 0, len(in.Cues))
	for _, c := range in.Cues {
		draft, _ := c["draft"].(string)
		cues = append(cues, map[string]any{
			"i":          c["i"],
			"reflection": "潤飾語氣與流暢度。",
			"text":       draft,
		})
	}
	return map[string]any{"cues": cues}, nil
}
