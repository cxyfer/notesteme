package compat

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"
)

// TestPropCompatAntisymmetry 驗證版本相容判斷的反身性、反對稱性、minor±1 規則與對任意輸入的安全性。
func TestPropCompatAntisymmetry(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cMaj := rapid.IntRange(0, 10).Draw(t, "cMaj")
		cMin := rapid.IntRange(0, 20).Draw(t, "cMin")
		cPat := rapid.IntRange(0, 20).Draw(t, "cPat")
		sMaj := rapid.IntRange(0, 10).Draw(t, "sMaj")
		sMin := rapid.IntRange(0, 20).Draw(t, "sMin")
		sPat := rapid.IntRange(0, 20).Draw(t, "sPat")

		cv := fmt.Sprintf("v%d.%d.%d", cMaj, cMin, cPat)
		sv := fmt.Sprintf("%d.%d.%d-rc.1", sMaj, sMin, sPat)

		// 反身性：自己一定相容於自己。
		if Check(cv, cv) != Compatible {
			t.Fatalf("版本 %s 應與自身相容", cv)
		}
		// 反對稱性：交換 client 與 server 時結果必對偶。
		ab := Check(cv, sv)
		ba := Check(sv, cv)
		switch ab {
		case Compatible:
			if ba != Compatible {
				t.Fatalf("反對稱性違反：Check(%s,%s)=Compatible 但 Check(%s,%s)=%v", cv, sv, sv, cv, ba)
			}
		case ClientTooOld:
			if ba != ServerTooOld {
				t.Fatalf("反對稱性違反：Check(%s,%s)=ClientTooOld 但 Check(%s,%s)=%v", cv, sv, sv, cv, ba)
			}
		case ServerTooOld:
			if ba != ClientTooOld {
				t.Fatalf("反對稱性違反：Check(%s,%s)=ServerTooOld 但 Check(%s,%s)=%v", cv, sv, sv, cv, ba)
			}
		}

		// 規格精確性：major 相同且 |minor 差| <= 1 必相容。
		diff := cMin - sMin
		if diff < 0 {
			diff = -diff
		}
		wantCompat := cMaj == sMaj && diff <= 1
		if (ab == Compatible) != wantCompat {
			t.Fatalf("Check(%s, %s) = %v，預期相容=%v", cv, sv, ab, wantCompat)
		}

		// 任意不可信輸入皆不得 panic 且必回傳合法 Verdict。
		rawA := rapid.String().Draw(t, "rawA")
		rawB := rapid.String().Draw(t, "rawB")
		v := Check(rawA, rawB)
		if v != Compatible && v != ClientTooOld && v != ServerTooOld {
			t.Fatalf("非法 Verdict：%v", v)
		}
		_ = Message(v, rawA, rawB)
	})
}
