# Formal Models & Verification (`formal/`)

本目錄存放 Notesteme 的形式化協定模型與 SMT 契約驗證腳本（Layer 4），以機械化方式在所有可達狀態與輸入組合上證明核心安全與一致性不變量。

## 檔案與驗證範圍

| 檔案 | 工具 | 驗證對象與核心定理 |
| --- | --- | --- |
| `pipeline_protocol.qnt` | Quint (`@informalsystems/quint`) | 佇列租約與世代隔離（fencing）、付費預留與防重複扣款、產出原子落地與 `pinned` 保護、Worker 鎖層級（`periodicMu` vs `roundMu`）無死結 |
| `auth_policy.py` | Z3 SMT (`z3-solver`) | Client 驗證（Bearer／Session／Proxy／OIDC／CSRF／`/mcp` 隔離）與 Hub 權限交集（`PAT_eff = expand(PAT) ∩ AccountPermissions`、`session_only` 路由隔離） |
| `profile_schema.py` | Z3 SMT (`z3-solver`) | `internal/profile` 設定約束矩陣（預設方案可滿足性、PRF-R5、`frames+agent`、DIG-R1、雙向 GEM-R1、BATCH-R1），並自動交叉比對 `internal/profile/stages.go` |

## 本機執行

```bash
make formal
```

或在個別工具上直接除錯：

```bash
npx --yes @informalsystems/quint@0.35.0 typecheck formal/pipeline_protocol.qnt
npx --yes @informalsystems/quint@0.35.0 test formal/pipeline_protocol.qnt
npx --yes @informalsystems/quint@0.35.0 run --invariant=invAll --max-samples=2000 --max-steps=25 formal/pipeline_protocol.qnt
uv run --with z3-solver python3 formal/auth_policy.py
uv run --with z3-solver python3 formal/profile_schema.py
```

## 與程式碼的對應（Model-to-Code Conformance）

- 執行期契約不變量集中在 `internal/invariant`，於 `internal/store`、`internal/queue`、`internal/cost` 生效；在測試或 `-tags=invariant_panic` 下會立即 fail-fast。
- `internal/pipeline/formal_conformance_test.go` 在真實 Go `store`＋`queue`＋`cost`＋`clock.Fake` 上重播 `pipeline_protocol.qnt` 的代表性故障與恢復軌跡，確保實作與模型不漂移。
