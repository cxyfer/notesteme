package invariant

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCheckPassesOnTrue(t *testing.T) {
	if !Strict() {
		t.Fatal("測試環境下 Strict() 必須為 true")
	}
	Check(context.Background(), true, "ok", "should not panic")
	CheckErr(context.Background(), nil, "ok")
}

func TestCheckPanicsInTestOnViolation(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("預期在測試環境違反不變量時 panic")
		}
		if s, ok := r.(string); !ok || !strings.Contains(s, "budget.negative") {
			t.Fatalf("panic 內容不符：%v", r)
		}
	}()
	Check(context.Background(), false, "budget.negative", "total must be >= 0", "total", -1)
}

func TestCheckErrPanicsInTestOnError(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("預期 CheckErr 收到非 nil 錯誤時 panic")
		}
		if s, ok := r.(string); !ok || !strings.Contains(s, "stage.invalid") {
			t.Fatalf("panic 內容不符：%v", r)
		}
	}()
	CheckErr(context.Background(), errors.New("bad state"), "stage.invalid")
}
