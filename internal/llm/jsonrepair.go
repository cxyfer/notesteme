package llm

import (
	"bytes"
	"strings"
)

// repairJSONObject 嘗試修復非 strict provider 常見的格式包裝與尾隨逗號：
//  1. 剝除 <think>...</think> 推理標籤（大小寫不敏感）。
//  2. 抽取 Markdown code fence（```json ... ```）內文。
//  3. 僅當原本有前導非 JSON 說明文字（或自 fence 取出）時，擷取單一平衡的 JSON 物件 {...}，
//     若後方仍有其他 JSON 值（如 `{"a":1} {"b":2}`）則不修復以保留嚴格拒絕行為。
//  4. 移除字串外部、物件/陣列結尾的尾隨逗號（`,}` / `,]`）。
func repairJSONObject(raw []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	cur := stripThinkBlocks(trimmed)
	cur = bytes.TrimSpace(cur)
	fromFence := false
	if inner, ok := extractMarkdownFence(cur); ok {
		cur = bytes.TrimSpace(inner)
		fromFence = true
	}

	startsWithObj := len(cur) > 0 && cur[0] == '{'
	if !startsWithObj && (len(cur) > 0 && cur[0] == '[') {
		// 最上層就是陣列時不要強行從裡面抽物件，維持 invalid_json 拒絕。
		return nil, false
	}

	if !startsWithObj || fromFence {
		if obj, ok := extractSingleObject(cur); ok {
			cur = obj
		}
	}

	cur = stripTrailingCommas(cur)
	cur = bytes.TrimSpace(cur)
	if len(cur) == 0 || cur[0] != '{' || bytes.Equal(cur, trimmed) {
		return nil, false
	}
	return cur, true
}

func stripThinkBlocks(b []byte) []byte {
	s := string(b)
	var out strings.Builder
	for len(s) > 0 {
		lower := asciiLower(s)
		openIdx := strings.Index(lower, "<think>")
		if openIdx < 0 {
			out.WriteString(s)
			break
		}
		closeIdx := strings.Index(lower[openIdx+len("<think>"):], "</think>")
		if closeIdx < 0 {
			out.WriteString(s)
			break
		}
		out.WriteString(s[:openIdx])
		s = s[openIdx+len("<think>")+closeIdx+len("</think>"):]
	}
	return []byte(out.String())
}

func extractMarkdownFence(b []byte) ([]byte, bool) {
	s := string(b)
	for len(s) > 0 {
		openIdx := strings.Index(s, "```")
		if openIdx < 0 {
			return nil, false
		}
		afterOpen := s[openIdx+3:]
		nl := strings.IndexByte(afterOpen, '\n')
		if nl < 0 {
			return nil, false
		}
		bodyStart := openIdx + 3 + nl + 1
		closeIdx := strings.Index(s[bodyStart:], "```")
		if closeIdx < 0 {
			return nil, false
		}
		candidate := strings.TrimSpace(s[bodyStart : bodyStart+closeIdx])
		if strings.Contains(candidate, "{") {
			return []byte(candidate), true
		}
		s = s[bodyStart+closeIdx+3:]
	}
	return nil, false
}

func extractSingleObject(b []byte) ([]byte, bool) {
	start := bytes.IndexByte(b, '{')
	if start < 0 {
		return nil, false
	}
	// 若在第一個 '{' 之前出現 '['，代表整個輸出是 JSON 陣列而非包了說明文字的物件。
	if arr := bytes.IndexByte(b[:start], '['); arr >= 0 {
		return nil, false
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(b); i++ {
		ch := b[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				tail := bytes.TrimSpace(b[i+1:])
				// 若後面還有另一個 JSON 結構或內容，不能吞掉，維持原有拒絕行為。
				if bytes.ContainsAny(tail, "{[") {
					return nil, false
				}
				return b[start : i+1], true
			}
		}
	}
	return nil, false
}

func stripTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString := false
	escaped := false
	for i := 0; i < len(b); i++ {
		ch := b[i]
		if inString {
			out = append(out, ch)
			if escaped {
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}
