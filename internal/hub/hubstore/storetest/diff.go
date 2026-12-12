package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/hub/hubstore"
)

func hubErrKind(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, hubstore.ErrNotFound):
		return "not_found"
	case errors.Is(err, hubstore.ErrLastIdentity):
		return "last_identity"
	case errors.Is(err, hubstore.ErrIdentityInUse):
		return "identity_in_use"
	case errors.Is(err, hubstore.ErrProviderLinked):
		return "provider_linked"
	default:
		return "other:" + err.Error()
	}
}

// RunDifferential 對兩個 hubstore.Store（例如 SQLite vs Postgres，或兩個獨立實例）
// 執行完全相同的隨機帳號、身分連結、群組與 OAuth state 操作序列，驗證兩者行為與錯誤語意 100% 等價。
func RunDifferential(t *testing.T, openA, openB Open) {
	ctx := context.Background()
	providers := []string{"github", "google", "linuxdo"}
	groups := []string{"contributors", "moderators", "admins"}

	rapid.Check(t, func(rt *rapid.T) {
		clkA := clock.NewFake(epoch)
		clkB := clock.NewFake(epoch)
		a := openA(t, clkA)
		b := openB(t, clkB)

		// 兩個 store 各自產生隨機 UUID，因此用索引對照同一位邏輯使用者。
		var usersA, usersB []string
		stateSeq := 0

		steps := rapid.IntRange(8, 25).Draw(rt, "steps")
		for range steps {
			op := rapid.SampledFrom([]string{"signin", "link", "unlink", "group", "oauth", "tick"}).Draw(rt, "op")
			switch op {
			case "signin":
				prov := rapid.SampledFrom(providers).Draw(rt, "prov")
				subj := fmt.Sprintf("sub-%d", rapid.IntRange(1, 5).Draw(rt, "subj"))
				login := fmt.Sprintf("user-%d", rapid.IntRange(1, 5).Draw(rt, "login"))
				in := ident(prov, subj, login)
				uA, createdA, errA := a.SignIn(ctx, in, login)
				uB, createdB, errB := b.SignIn(ctx, in, login)
				if hubErrKind(errA) != hubErrKind(errB) || createdA != createdB || uA.DisplayName != uB.DisplayName {
					rt.Fatalf("SignIn(%s,%s) 分歧：A=(%v,%s,%v) vs B=(%v,%s,%v)", prov, subj, createdA, uA.DisplayName, errA, createdB, uB.DisplayName, errB)
				}
				if errA == nil && createdA {
					usersA = append(usersA, uA.ID)
					usersB = append(usersB, uB.ID)
				}

			case "link":
				if len(usersA) == 0 {
					continue
				}
				idx := rapid.IntRange(0, len(usersA)-1).Draw(rt, "uIdx")
				prov := rapid.SampledFrom(providers).Draw(rt, "prov")
				subj := fmt.Sprintf("sub-%d", rapid.IntRange(1, 6).Draw(rt, "subj"))
				in := ident(prov, subj, "linked-"+subj)
				_, errA := a.LinkIdentity(ctx, usersA[idx], in)
				_, errB := b.LinkIdentity(ctx, usersB[idx], in)
				if hubErrKind(errA) != hubErrKind(errB) {
					rt.Fatalf("LinkIdentity(%d,%s,%s) 錯誤分歧：A=%v vs B=%v", idx, prov, subj, errA, errB)
				}

			case "unlink":
				if len(usersA) == 0 {
					continue
				}
				idx := rapid.IntRange(0, len(usersA)-1).Draw(rt, "uIdx")
				prov := rapid.SampledFrom(providers).Draw(rt, "prov")
				errA := a.UnlinkIdentity(ctx, usersA[idx], prov, "")
				errB := b.UnlinkIdentity(ctx, usersB[idx], prov, "")
				if hubErrKind(errA) != hubErrKind(errB) {
					rt.Fatalf("UnlinkIdentity(%d,%s) 錯誤分歧：A=%v vs B=%v", idx, prov, errA, errB)
				}

			case "group":
				if len(usersA) == 0 {
					continue
				}
				idx := rapid.IntRange(0, len(usersA)-1).Draw(rt, "uIdx")
				grp := rapid.SampledFrom(groups).Draw(rt, "group")
				member := rapid.Bool().Draw(rt, "member")
				chA, errA := a.SetManualGroup(ctx, "", usersA[idx], grp, member)
				chB, errB := b.SetManualGroup(ctx, "", usersB[idx], grp, member)
				if hubErrKind(errA) != hubErrKind(errB) || chA != chB {
					rt.Fatalf("SetManualGroup(%d,%s,%v) 分歧：A=(%v,%v) vs B=(%v,%v)", idx, grp, member, chA, errA, chB, errB)
				}

			case "oauth":
				stateSeq++
				hash := fmt.Sprintf("state-hash-%d", stateSeq)
				prov := rapid.SampledFrom(providers).Draw(rt, "prov")
				exp := clkA.Now().Add(5 * time.Minute)
				st := hubstore.OAuthState{
					StateHash: hash, Provider: prov, Intent: hubstore.IntentLogin,
					VerifierNonce: []byte("123456789012"), VerifierSealed: []byte("sealed"),
					ExpiresAt: exp,
				}
				if errA, errB := a.CreateOAuthState(ctx, st), b.CreateOAuthState(ctx, st); hubErrKind(errA) != hubErrKind(errB) {
					rt.Fatalf("CreateOAuthState 分歧：A=%v vs B=%v", errA, errB)
				}
				// 第一次 Consume 必成功，第二次必 ErrNotFound。
				_, errA1 := a.ConsumeOAuthState(ctx, hash, prov)
				_, errB1 := b.ConsumeOAuthState(ctx, hash, prov)
				_, errA2 := a.ConsumeOAuthState(ctx, hash, prov)
				_, errB2 := b.ConsumeOAuthState(ctx, hash, prov)
				if hubErrKind(errA1) != hubErrKind(errB1) || hubErrKind(errA2) != hubErrKind(errB2) || !errors.Is(errA2, hubstore.ErrNotFound) {
					rt.Fatalf("ConsumeOAuthState 分歧：first=(%v,%v) second=(%v,%v)", errA1, errB1, errA2, errB2)
				}

			case "tick":
				d := time.Duration(rapid.IntRange(1, 30).Draw(rt, "sec")) * time.Second
				clkA.Advance(d)
				clkB.Advance(d)
			}
		}

		// 最終一致性檢查：帳號數、每位帳號的身分序列與群組集合必須完全相同。
		cntA, errA := a.CountUsers(ctx)
		cntB, errB := b.CountUsers(ctx)
		if errA != nil || errB != nil || cntA != cntB {
			rt.Fatalf("CountUsers 分歧：A=(%d,%v) vs B=(%d,%v)", cntA, errA, cntB, errB)
		}
		for i := range usersA {
			idA, errA := a.Identities(ctx, usersA[i])
			idB, errB := b.Identities(ctx, usersB[i])
			if errA != nil || errB != nil || len(idA) != len(idB) {
				rt.Fatalf("user[%d] Identities 長度分歧：A=%d(%v) vs B=%d(%v)", i, len(idA), errA, len(idB), errB)
			}
			for j := range idA {
				if idA[j].Provider != idB[j].Provider || idA[j].Subject != idB[j].Subject || idA[j].Login != idB[j].Login {
					rt.Fatalf("user[%d] Identity[%d] 分歧：%#v vs %#v", i, j, idA[j], idB[j])
				}
			}
			gmA, errA := a.GroupMemberships(ctx, usersA[i])
			gmB, errB := b.GroupMemberships(ctx, usersB[i])
			if errA != nil || errB != nil {
				rt.Fatalf("GroupMemberships 錯誤：A=%v B=%v", errA, errB)
			}
			var gsA, gsB []string
			for _, g := range gmA {
				gsA = append(gsA, g.Group+":"+g.Source)
			}
			for _, g := range gmB {
				gsB = append(gsB, g.Group+":"+g.Source)
			}
			slices.Sort(gsA)
			slices.Sort(gsB)
			if !slices.Equal(gsA, gsB) {
				rt.Fatalf("user[%d] GroupMemberships 分歧：%v vs %v", i, gsA, gsB)
			}
		}
	})
}
