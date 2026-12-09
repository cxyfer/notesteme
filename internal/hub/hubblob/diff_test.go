package hubblob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"pgregory.net/rapid"
)

func diffBlobErrClass(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrHashMismatch):
		return "hash_mismatch"
	default:
		return "other:" + err.Error()
	}
}

// TestDiffBlobFSvsS3 以差分測試對 FS 與 S3 實作執行相同隨機操作序列，確認結果與錯誤語意完全等價。
func TestDiffBlobFSvsS3(t *testing.T) {
	ctx := context.Background()
	rapid.Check(t, func(rt *rapid.T) {
		fsStore, err := NewFS(t.TempDir())
		if err != nil {
			rt.Fatal(err)
		}
		s3Store, _ := newFakeStore(t, nil)

		var knownKeys []string
		steps := rapid.IntRange(5, 25).Draw(rt, "steps")
		for range steps {
			op := rapid.SampledFrom([]string{"put", "put_mismatch", "exists", "open", "delete", "invalid_key"}).Draw(rt, "op")
			switch op {
			case "put":
				payload := rapid.SliceOfN(rapid.Byte(), 0, 256).Draw(rt, "payload")
				withExpected := rapid.Bool().Draw(rt, "withExpected")
				expected := ""
				if withExpected {
					expected = sum(string(payload))
				}
				shaA, nA, errA := fsStore.Put(ctx, bytes.NewReader(payload), expected)
				shaB, nB, errB := s3Store.Put(ctx, bytes.NewReader(payload), expected)
				if diffBlobErrClass(errA) != diffBlobErrClass(errB) || shaA != shaB || nA != nB {
					rt.Fatalf("Put 行為分歧：FS=(%s,%d,%v) vs S3=(%s,%d,%v)", shaA, nA, errA, shaB, nB, errB)
				}
				if errA == nil {
					knownKeys = append(knownKeys, shaA)
				}

			case "put_mismatch":
				payload := rapid.SliceOfN(rapid.Byte(), 1, 64).Draw(rt, "payload")
				wrong := sum("different:" + string(payload))
				_, _, errA := fsStore.Put(ctx, bytes.NewReader(payload), wrong)
				_, _, errB := s3Store.Put(ctx, bytes.NewReader(payload), wrong)
				if diffBlobErrClass(errA) != diffBlobErrClass(errB) || !errors.Is(errA, ErrHashMismatch) {
					rt.Fatalf("Put mismatch 行為分歧：FS=%v vs S3=%v", errA, errB)
				}

			case "exists":
				k := sum("missing")
				if len(knownKeys) > 0 && rapid.Bool().Draw(rt, "useKnown") {
					k = rapid.SampledFrom(knownKeys).Draw(rt, "key")
				}
				okA, errA := fsStore.Exists(ctx, k)
				okB, errB := s3Store.Exists(ctx, k)
				if diffBlobErrClass(errA) != diffBlobErrClass(errB) || okA != okB {
					rt.Fatalf("Exists(%s) 行為分歧：FS=(%v,%v) vs S3=(%v,%v)", k, okA, errA, okB, errB)
				}

			case "open":
				k := sum("missing")
				if len(knownKeys) > 0 && rapid.Bool().Draw(rt, "useKnown") {
					k = rapid.SampledFrom(knownKeys).Draw(rt, "key")
				}
				rA, errA := fsStore.Open(ctx, k)
				rB, errB := s3Store.Open(ctx, k)
				if diffBlobErrClass(errA) != diffBlobErrClass(errB) {
					if rA != nil {
						_ = rA.Close()
					}
					if rB != nil {
						_ = rB.Close()
					}
					rt.Fatalf("Open(%s) 錯誤分歧：FS=%v vs S3=%v", k, errA, errB)
				}
				if errA == nil {
					bA, eA := io.ReadAll(rA)
					_ = rA.Close()
					bB, eB := io.ReadAll(rB)
					_ = rB.Close()
					if eA != nil || eB != nil || !bytes.Equal(bA, bB) {
						rt.Fatalf("Open(%s) 內容分歧：eA=%v eB=%v lenA=%d lenB=%d", k, eA, eB, len(bA), len(bB))
					}
				}

			case "delete":
				k := sum("missing")
				if len(knownKeys) > 0 && rapid.Bool().Draw(rt, "useKnown") {
					k = rapid.SampledFrom(knownKeys).Draw(rt, "key")
				}
				errA := fsStore.Delete(ctx, k)
				errB := s3Store.Delete(ctx, k)
				if diffBlobErrClass(errA) != diffBlobErrClass(errB) {
					rt.Fatalf("Delete(%s) 行為分歧：FS=%v vs S3=%v", k, errA, errB)
				}

			case "invalid_key":
				bad := rapid.SampledFrom([]string{"", "../etc/passwd", "not-a-sha", "AAAA"}).Draw(rt, "badKey")
				okA, errA := fsStore.Exists(ctx, bad)
				okB, errB := s3Store.Exists(ctx, bad)
				if okA != okB || diffBlobErrClass(errA) != diffBlobErrClass(errB) {
					rt.Fatalf("InvalidKey Exists(%q) 分歧：FS=(%v,%v) vs S3=(%v,%v)", bad, okA, errA, okB, errB)
				}
				_, errOA := fsStore.Open(ctx, bad)
				_, errOB := s3Store.Open(ctx, bad)
				if diffBlobErrClass(errOA) != diffBlobErrClass(errOB) {
					rt.Fatalf("InvalidKey Open(%q) 分歧：FS=%v vs S3=%v", bad, errOA, errOB)
				}
			}
		}
	})
}
