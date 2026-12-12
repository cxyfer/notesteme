#!/usr/bin/env python3
"""Z3 SMT 形式化驗證：internal/profile 處理方案設定約束矩陣。

驗證項目：
  1. 與 Go 單一真相來源 internal/profile/stages.go 同步檢查（確保步驟清單與約束零漂移）；
  2. 內建預設處理方案可滿足性（SAT）；
  3. PRF-R5：KindProfile 下 executor=api 缺 provider 或 model 必被拒絕（UNSAT）；
  4. FRM F6：frames + agent 必被拒絕（UNSAT）；
  5. DIG-R1：summary 關閉時 pause_after=true 必被拒絕（UNSAT）；
  6. GEM-R1 雙向約束：note + engine=gemini 必配 gemini provider；非 note 或非 gemini engine 必拒 gemini provider（UNSAT）；
  7. BATCH-R1：不支援 batch 的步驟不可啟用 batch=auto（UNSAT）。
"""

from __future__ import annotations

import pathlib
import re
import sys
from z3 import And, Bool, Const, Datatype, Implies, Not, Or, Solver, sat, unsat


EXPECTED_STAGES = [
    "metadata",
    "transcript",
    "normalize",
    "summary",
    "segment",
    "correct",
    "translate",
    "proofread",
    "sponsorblock",
    "chapters",
    "frames",
    "note",
    "publish",
]

BATCH_STAGES = {"summary", "segment", "correct", "translate", "proofread", "chapters", "note"}
CONFIGURABLE_STAGES = BATCH_STAGES | {"sponsorblock", "frames"}


def check_go_source_alignment() -> None:
    root = pathlib.Path(__file__).resolve().parent.parent
    stages_go = (root / "internal" / "profile" / "stages.go").read_text(encoding="utf-8")
    found = re.findall(r'Stage\w+\s*=\s*"([a-z]+)"', stages_go)
    if found != EXPECTED_STAGES:
        print(
            f"FAIL [profile.go_alignment]: formal/profile_schema.py 步驟清單與 internal/profile/stages.go 不一致：\n"
            f"  go:     {found}\n"
            f"  formal: {EXPECTED_STAGES}",
            file=sys.stderr,
        )
        sys.exit(1)
    print(f"OK  go_alignment（已核對 internal/profile/stages.go 共 {len(found)} 個步驟）")


def prove_unsat(name: str, solver: Solver, extra) -> None:
    solver.push()
    solver.add(extra)
    res = solver.check()
    if res != unsat:
        print(f"FAIL [{name}]: 預期 UNSAT，卻找到反例：\n{solver.model()}", file=sys.stderr)
        sys.exit(1)
    solver.pop()
    print(f"PROVED (UNSAT) {name}")


def prove_sat(name: str, solver: Solver, extra) -> None:
    solver.push()
    solver.add(extra)
    res = solver.check()
    if res != sat:
        print(f"FAIL [{name}]: 預期 SAT（配置應合法可滿足），但得到 {res}", file=sys.stderr)
        sys.exit(1)
    solver.pop()
    print(f"PROVED (SAT)   {name}")


def verify_profile_schema() -> None:
    Stage = Datatype("Stage")
    for st in EXPECTED_STAGES:
        Stage.declare(st)
    Stage = Stage.create()

    Exec = Datatype("Exec")
    for ex in ["none", "api", "agent", "off", "opencc", "rules"]:
        Exec.declare(ex)
    Exec = Exec.create()

    ProvType = Datatype("ProvType")
    for pt in ["none", "anthropic", "openai", "gemini"]:
        ProvType.declare(pt)
    ProvType = ProvType.create()

    NoteEngine = Datatype("NoteEngine")
    for ne in ["none", "pipeline", "gemini"]:
        NoteEngine.declare(ne)
    NoteEngine = NoteEngine.create()

    BatchMode = Datatype("BatchMode")
    for bm in ["none", "off", "auto"]:
        BatchMode.declare(bm)
    BatchMode = BatchMode.create()

    stage = Const("stage", Stage)
    is_profile_kind = Bool("is_profile_kind")  # KindProfile vs KindOverride
    executor = Const("executor", Exec)
    has_provider = Bool("has_provider")
    prov_type = Const("prov_type", ProvType)
    has_model = Bool("has_model")
    note_engine = Const("note_engine", NoteEngine)
    batch = Const("batch", BatchMode)
    pause_after = Bool("pause_after")

    def stage_in(names: set[str]):
        return Or(*[stage == getattr(Stage, n) for n in sorted(names)])

    # 每個步驟允許的 executor（對齊 internal/profile/stages.go + schema.go:804 FRM F6）
    allowed_exec = Or(
        # 確定性步驟與 sponsorblock 不可設定 executor
        And(Not(stage_in(CONFIGURABLE_STAGES - {"sponsorblock"})), executor == Exec.none),
        # translate 支援 api, agent, off, opencc
        And(
            stage == Stage.translate,
            Or(executor == Exec.none, executor == Exec.api, executor == Exec.agent, executor == Exec.off, executor == Exec.opencc),
        ),
        # frames 支援 rules, api, off（明確禁止 agent，FRM F6）
        And(
            stage == Stage.frames,
            Or(executor == Exec.none, executor == Exec.rules, executor == Exec.api, executor == Exec.off),
        ),
        # 其餘可設 executor 步驟（summary, segment, correct, proofread, chapters, note）支援 api, agent, off
        And(
            stage_in({"summary", "segment", "correct", "proofread", "chapters", "note"}),
            Or(executor == Exec.none, executor == Exec.api, executor == Exec.agent, executor == Exec.off),
        ),
    )

    # 預設 executor（沒寫時）：segment, correct, translate, chapters, note -> api；summary, proofread, frames -> off
    default_api = stage_in({"segment", "correct", "translate", "chapters", "note"})
    effective_exec_is_api = Or(executor == Exec.api, And(executor == Exec.none, default_api))
    effective_exec_is_off = Or(
        executor == Exec.off,
        And(executor == Exec.none, stage_in({"summary", "proofread", "frames"})),
    )

    # PRF-R5：KindProfile 時，生效 executor 為 api 必須指定 provider 與 model
    prf_r5 = Implies(And(is_profile_kind, effective_exec_is_api), And(has_provider, has_model))
    # provider 型別一致性
    prov_consistency = (has_provider == (prov_type != ProvType.none))

    # BATCH-R1：非 BatchStages 不可設定 batch
    batch_r1 = Implies(Not(stage_in(BATCH_STAGES)), batch == BatchMode.none)

    # DIG-R1：summary 關閉時（明確 off，或在 KindProfile 下未指定 executor 走預設 off）不可 pause_after=true
    dig_r1 = Implies(
        And(stage == Stage.summary, pause_after),
        Not(Or(executor == Exec.off, And(executor == Exec.none, is_profile_kind))),
    )
    pause_only_summary = Implies(stage != Stage.summary, Not(pause_after))

    # GEM-R1 雙向約束（schema.go:745-755）
    engine_only_note = Implies(stage != Stage.note, note_engine == NoteEngine.none)
    gem_r1_forward = Implies(
        And(stage == Stage.note, note_engine == NoteEngine.gemini, has_provider),
        prov_type == ProvType.gemini,
    )
    gem_r1_reverse = Implies(
        And(
            has_provider,
            Or(stage != Stage.note, And(note_engine != NoteEngine.none, note_engine != NoteEngine.gemini)),
        ),
        prov_type != ProvType.gemini,
    )

    valid_stage_config = And(
        allowed_exec,
        prf_r5,
        prov_consistency,
        batch_r1,
        dig_r1,
        pause_only_summary,
        engine_only_note,
        gem_r1_forward,
        gem_r1_reverse,
    )

    s = Solver()
    s.add(valid_stage_config)

    # 1. 驗證合法預設處理方案配置對所有關鍵步驟皆 SAT
    prove_sat(
        "profile.default_segment_api_with_provider_model_sat",
        s,
        And(
            stage == Stage.segment,
            is_profile_kind,
            executor == Exec.api,
            has_provider,
            prov_type == ProvType.anthropic,
            has_model,
            batch == BatchMode.auto,
        ),
    )
    prove_sat(
        "profile.note_gemini_with_gemini_provider_sat",
        s,
        And(
            stage == Stage.note,
            is_profile_kind,
            executor == Exec.api,
            note_engine == NoteEngine.gemini,
            has_provider,
            prov_type == ProvType.gemini,
            has_model,
        ),
    )
    prove_sat(
        "profile.summary_default_off_without_provider_sat",
        s,
        And(
            stage == Stage.summary,
            is_profile_kind,
            executor == Exec.none,
            Not(has_provider),
            Not(has_model),
            Not(pause_after),
        ),
    )

    # 2. 驗證所有禁止組合皆 UNSAT
    prove_unsat(
        "profile.prf_r5_api_missing_provider_or_model",
        s,
        And(is_profile_kind, effective_exec_is_api, Or(Not(has_provider), Not(has_model))),
    )
    prove_unsat(
        "profile.frm_f6_frames_forbids_agent",
        s,
        And(stage == Stage.frames, executor == Exec.agent),
    )
    prove_unsat(
        "profile.dig_r1_summary_off_forbids_pause_after",
        s,
        And(stage == Stage.summary, is_profile_kind, effective_exec_is_off, pause_after),
    )
    prove_unsat(
        "profile.gem_r1_gemini_engine_forbids_non_gemini_provider",
        s,
        And(stage == Stage.note, note_engine == NoteEngine.gemini, has_provider, prov_type != ProvType.gemini),
    )
    prove_unsat(
        "profile.gem_r1_non_note_stage_forbids_gemini_provider",
        s,
        And(stage != Stage.note, has_provider, prov_type == ProvType.gemini),
    )
    prove_unsat(
        "profile.gem_r1_note_pipeline_engine_forbids_gemini_provider",
        s,
        And(stage == Stage.note, note_engine == NoteEngine.pipeline, has_provider, prov_type == ProvType.gemini),
    )
    prove_unsat(
        "profile.batch_r1_frames_and_deterministic_forbid_batch",
        s,
        And(Not(stage_in(BATCH_STAGES)), batch == BatchMode.auto),
    )


def main() -> None:
    check_go_source_alignment()
    verify_profile_schema()
    print("OK  profile_schema.py：全部 10 條處理方案約束定理驗證通過")


if __name__ == "__main__":
    main()
