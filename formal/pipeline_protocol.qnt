// Notesteme 核心並發、故障恢復、付費保護與鎖層級協定模型（Quint / TLA+ 語意）。
//
// 對應實作：
//   - internal/queue/queue.go, internal/store/tasks.go（租約、RecoverStale、lease_token fencing）
//   - internal/cost/service.go（Reserve、Settle 冪等性、DeleteOrphanReservations、預算上限）
//   - internal/pipeline/{engine,rerun,executor}.go, internal/store/artifacts.go（世代切換、原子落地、pinned GC 保護）
//   - internal/worker/worker.go（periodicMu 與 roundMu 鎖層級：Periodic 可取 periodicMu->roundMu，絕不反向）
module pipeline_protocol {
  // ---- 狀態變數 ----
  // 時間與租約（邏輯 tick）
  var now: int
  var activeGen: int             // 目前最新世代（每次 Rerun 遞增）
  var leased: bool               // 是否有正在執行的租約
  var leaseGen: int              // 持有租約的世代
  var leaseToken: int            // 單調遞增的租約權杖（fencing token）
  var leaseDeadline: int         // 租約到期時間
  var committedGen: int          // 最後成功寫回的世代（0 代表尚未寫回）
  var staleWriteOccurred: bool   // 檢查哨兵：是否有過期世代或失效權杖成功寫回

  // 成本與付費保護（微美元抽象為單位金額）
  var budgetCap: int             // 月預算上限
  var actualSpend: int           // 已結算實付金額
  var reservedAmount: int        // 目前預留中金額
  var resToken: int              // 預留所綁定的租約權杖（0 代表無預留）
  var paidState: str             // "none" | "reserved" | "paid_returned" | "paid_landed"
  var landedGens: Set[int]       // 已經完成付費落地的世代集合（同世代不可再扣款）
  var doubleSpendOccurred: bool  // 檢查哨兵：已落地世代是否再次付費

  // 產出版本與 Pinning / GC
  var nextArtId: int
  var existingArts: Set[int]
  var pinnedArts: Set[int]
  var currentArt: int            // 0 代表尚無產出

  // Worker 鎖層級（對應 internal/worker/worker.go 的 periodicMu 與 roundMu）
  // periodicHolder: "none" | "periodic" | "stop"
  // roundHolder:    "none" | "periodic" | "round" | "cancel" | "stop"
  // 規則（ADR-0015 / worker.go:54-62）：
  //   - periodic 路徑先拿 periodicMu，若觸發 Cancel 可再拿 roundMu（order: periodicMu -> roundMu）
  //   - round / cancel 路徑只拿 roundMu，絕不請求 periodicMu
  //   - stop（StopClaiming）先拿 roundMu 設 draining 後釋放，再單獨等 periodicMu（不同時持有）
  var periodicHolder: str
  var roundHolder: str
  var waitingForPeriodic: Set[str]
  var waitingForRound: Set[str]

  val LEASE_LEN = 3
  val CALL_EST = 2

  // ---- 初始狀態 ----
  action init = all {
    now' = 0,
    activeGen' = 1,
    leased' = false,
    leaseGen' = 0,
    leaseToken' = 0,
    leaseDeadline' = 0,
    committedGen' = 0,
    staleWriteOccurred' = false,

    budgetCap' = 10,
    actualSpend' = 0,
    reservedAmount' = 0,
    resToken' = 0,
    paidState' = "none",
    landedGens' = Set(),
    doubleSpendOccurred' = false,

    nextArtId' = 1,
    existingArts' = Set(),
    pinnedArts' = Set(),
    currentArt' = 0,

    periodicHolder' = "none",
    roundHolder' = "none",
    waitingForPeriodic' = Set(),
    waitingForRound' = Set(),
  }

  // ---- 輔助：保持不變的欄位群組 ----
  action unchangedLock = all {
    periodicHolder' = periodicHolder,
    roundHolder' = roundHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
  }

  action unchangedArt = all {
    nextArtId' = nextArtId,
    existingArts' = existingArts,
    pinnedArts' = pinnedArts,
    currentArt' = currentArt,
  }

  action unchangedCost = all {
    budgetCap' = budgetCap,
    actualSpend' = actualSpend,
    reservedAmount' = reservedAmount,
    resToken' = resToken,
    paidState' = paidState,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
  }

  action unchangedLease = all {
    now' = now,
    activeGen' = activeGen,
    leased' = leased,
    leaseGen' = leaseGen,
    leaseToken' = leaseToken,
    leaseDeadline' = leaseDeadline,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
  }

  // ---- 協定動作 ----

  // 1. 領取目前世代的任務租約（若尚未領取且該世代尚未完成落地）。
  action claimTask = all {
    not(leased),
    not(landedGens.contains(activeGen)),
    leased' = true,
    leaseGen' = activeGen,
    leaseToken' = leaseToken + 1,
    leaseDeadline' = now + LEASE_LEN,
    now' = now,
    activeGen' = activeGen,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
    unchangedCost,
    unchangedArt,
    unchangedLock,
  }

  // 2. 預留預算：必須持有有效租約、尚未有預留、且未超過預算上限。
  action reserveBudget = all {
    leased,
    leaseGen == activeGen,
    paidState == "none",
    not(landedGens.contains(leaseGen)),
    actualSpend + reservedAmount + CALL_EST <= budgetCap,
    reservedAmount' = reservedAmount + CALL_EST,
    resToken' = leaseToken,
    paidState' = "reserved",
    budgetCap' = budgetCap,
    actualSpend' = actualSpend,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
    unchangedLease,
    unchangedArt,
    unchangedLock,
  }

  // 3. 外部付費供應商回傳結果（此時已扣費，但尚未原子落盤）。
  action providerReturns = all {
    leased,
    paidState == "reserved",
    resToken == leaseToken,
    paidState' = "paid_returned",
    budgetCap' = budgetCap,
    actualSpend' = actualSpend,
    reservedAmount' = reservedAmount,
    resToken' = resToken,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
    unchangedLease,
    unchangedArt,
    unchangedLock,
  }

  // 4. 原子落地產出並結算費用：僅在 leaseGen == activeGen 且權杖相符時寫回並標記 landed。
  action landAndSettle = {
    nondet actual = oneOf(Set(1, 2, 3))
    all {
      leased,
      paidState == "paid_returned",
      resToken == leaseToken,
      leaseGen == activeGen,
      // 結算費用並釋放預留
      actualSpend' = actualSpend + actual,
      reservedAmount' = reservedAmount - CALL_EST,
      resToken' = 0,
      paidState' = "paid_landed",
      landedGens' = landedGens.union(Set(leaseGen)),
      doubleSpendOccurred' = (doubleSpendOccurred or landedGens.contains(leaseGen)),
      budgetCap' = budgetCap,
      // 寫入新版本產出並成為 current
      existingArts' = existingArts.union(Set(nextArtId)),
      currentArt' = nextArtId,
      nextArtId' = nextArtId + 1,
      pinnedArts' = pinnedArts,
      // 完成任務、釋放租約並記錄 committedGen
      leased' = false,
      committedGen' = leaseGen,
      staleWriteOccurred' = (staleWriteOccurred or (leaseGen < committedGen)),
      now' = now,
      activeGen' = activeGen,
      leaseGen' = leaseGen,
      leaseToken' = leaseToken,
      leaseDeadline' = leaseDeadline,
      unchangedLock,
    }
  }

  // 5. 舊世代任務嘗試在 Rerun 之後寫回（Fencing 驗證：因 leaseGen != activeGen 必須被擋下，不可改變 committedGen 或 currentArt）。
  // 若外部供應商已回傳（paid_returned），仍須結算實付金額並釋放預留，但絕不寫入過期產出。
  action staleCommitBlocked = all {
    leased,
    leaseGen < activeGen,
    leased' = false,
    actualSpend' = if (resToken == leaseToken and paidState == "paid_returned") actualSpend + CALL_EST else actualSpend,
    reservedAmount' = if (resToken == leaseToken and (paidState == "reserved" or paidState == "paid_returned")) reservedAmount - CALL_EST else reservedAmount,
    resToken' = if (resToken == leaseToken) 0 else resToken,
    paidState' = if (resToken == leaseToken) "none" else paidState,
    budgetCap' = budgetCap,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
    now' = now,
    activeGen' = activeGen,
    leaseGen' = leaseGen,
    leaseToken' = leaseToken,
    leaseDeadline' = leaseDeadline,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
    unchangedArt,
    unchangedLock,
  }

  // 6. 使用者觸發 Rerun（建立新世代並重置 paidState 供新世代執行）。
  action rerun = all {
    activeGen < 6,
    activeGen' = activeGen + 1,
    // 舊世代的已落地狀態留在 landedGens 中；若正在預留中，待 stale 攔截或 RecoverStale 清理。
    paidState' = if (paidState == "paid_landed") "none" else paidState,
    budgetCap' = budgetCap,
    actualSpend' = actualSpend,
    reservedAmount' = reservedAmount,
    resToken' = resToken,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
    now' = now,
    leased' = leased,
    leaseGen' = leaseGen,
    leaseToken' = leaseToken,
    leaseDeadline' = leaseDeadline,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
    unchangedArt,
    unchangedLock,
  }

  // 7. 時鐘前進。
  action advanceClock = all {
    now < 20,
    now' = now + 1,
    activeGen' = activeGen,
    leased' = leased,
    leaseGen' = leaseGen,
    leaseToken' = leaseToken,
    leaseDeadline' = leaseDeadline,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
    unchangedCost,
    unchangedArt,
    unchangedLock,
  }

  // 8. 崩潰或租約到期後執行 RecoverStale（PIPE-R11 + COST-R5）：
  // 釋放過期租約，並在同一個交易清理孤兒預留（DeleteOrphanReservations）。
  action recoverStale = all {
    leased,
    now >= leaseDeadline,
    leased' = false,
    reservedAmount' = if (resToken == leaseToken and (paidState == "reserved" or paidState == "paid_returned")) 0 else reservedAmount,
    resToken' = if (resToken == leaseToken) 0 else resToken,
    paidState' = if (resToken == leaseToken and paidState != "paid_landed") "none" else paidState,
    budgetCap' = budgetCap,
    actualSpend' = actualSpend,
    landedGens' = landedGens,
    doubleSpendOccurred' = doubleSpendOccurred,
    now' = now,
    activeGen' = activeGen,
    leaseGen' = leaseGen,
    leaseToken' = leaseToken,
    leaseDeadline' = leaseDeadline,
    committedGen' = committedGen,
    staleWriteOccurred' = staleWriteOccurred,
    unchangedArt,
    unchangedLock,
  }

  // 9. 釘選（Pin）任意現存產出，保護其永不被 GC 清除。
  action pinArtifact = all {
    existingArts.size() > 0,
    nondet id = oneOf(existingArts)
    pinnedArts' = pinnedArts.union(Set(id)),
    nextArtId' = nextArtId,
    existingArts' = existingArts,
    currentArt' = currentArt,
    unchangedLease,
    unchangedCost,
    unchangedLock,
  }

  // 10. 舊版本產出 GC（PurgeOldArtifacts）：只刪除既非 current 也非 pinned 的產出。
  action purgeOldArtifacts = {
    val removable = existingArts.filter(id => id != currentArt and not(pinnedArts.contains(id)))
    all {
      removable.size() > 0,
      existingArts' = existingArts.exclude(removable),
      nextArtId' = nextArtId,
      pinnedArts' = pinnedArts,
      currentArt' = currentArt,
      unchangedLease,
      unchangedCost,
      unchangedLock,
    }
  }

  // 11. Worker 鎖協議動作（驗證 periodicMu <-> roundMu 永不死結）。
  // Periodic 取得 periodicMu（規則：只能先拿 periodicMu）。
  action periodicLockPeriodic = all {
    periodicHolder == "none",
    roundHolder != "periodic",
    periodicHolder' = "periodic",
    roundHolder' = roundHolder,
    waitingForPeriodic' = waitingForPeriodic.exclude(Set("periodic")),
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  // Periodic 在持有 periodicMu 之下，呼叫 Cancel 需要取得 roundMu。
  action periodicLockRound = all {
    periodicHolder == "periodic",
    roundHolder == "none",
    periodicHolder' = periodicHolder,
    roundHolder' = "periodic",
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound.exclude(Set("periodic")),
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  // Periodic 依相反順序釋放（先 roundMu 再 periodicMu）。
  action periodicUnlock = all {
    periodicHolder == "periodic",
    roundHolder' = if (roundHolder == "periodic") "none" else roundHolder,
    periodicHolder' = if (roundHolder == "periodic") periodicHolder else "none",
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  // RunRound／Cancel 單獨取得與釋放 roundMu（絕不觸碰 periodicMu）。
  action roundLock = all {
    roundHolder == "none",
    roundHolder' = "round",
    periodicHolder' = periodicHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  action roundUnlock = all {
    roundHolder == "round",
    roundHolder' = "none",
    periodicHolder' = periodicHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  // StopClaiming：先單獨取 roundMu 設 draining 後釋放，再單獨等 periodicMu（兩鎖永不同時持有）。
  action stopAcquireRound = all {
    roundHolder == "none",
    periodicHolder != "stop",
    roundHolder' = "stop",
    periodicHolder' = periodicHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  action stopReleaseRound = all {
    roundHolder == "stop",
    roundHolder' = "none",
    periodicHolder' = periodicHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  action stopAcquirePeriodic = all {
    periodicHolder == "none",
    roundHolder != "stop",
    periodicHolder' = "stop",
    roundHolder' = roundHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  action stopReleasePeriodic = all {
    periodicHolder == "stop",
    periodicHolder' = "none",
    roundHolder' = roundHolder,
    waitingForPeriodic' = waitingForPeriodic,
    waitingForRound' = waitingForRound,
    unchangedLease,
    unchangedCost,
    unchangedArt,
  }

  // ---- 狀態轉移 ----
  action step = any {
    claimTask,
    reserveBudget,
    providerReturns,
    landAndSettle,
    staleCommitBlocked,
    rerun,
    advanceClock,
    recoverStale,
    pinArtifact,
    purgeOldArtifacts,
    periodicLockPeriodic,
    periodicLockRound,
    periodicUnlock,
    roundLock,
    roundUnlock,
    stopAcquireRound,
    stopReleaseRound,
    stopAcquirePeriodic,
    stopReleasePeriodic,
  }

  // ---- 形式化不變量 ----

  // 不變量 1：已落地世代絕不再重複付費。
  val invNoDoubleSpendAfterLanded = not(doubleSpendOccurred)

  // 不變量 2：舊世代任務絕無法覆蓋較新世代的結果，且 committedGen 不得超過 activeGen。
  val invNoStaleWrite = not(staleWriteOccurred) and committedGen <= activeGen

  // 不變量 3：帳務非負且預留狀態與金額一致，未持有有效租約時不應殘留未清理之孤兒預留（已過期經 RecoverStale 即歸零）。
  val invBudgetConservation = all {
    actualSpend >= 0,
    reservedAmount >= 0,
    (paidState == "reserved" or paidState == "paid_returned") implies (reservedAmount == CALL_EST),
    (paidState == "none" or paidState == "paid_landed") implies (reservedAmount == 0),
  }

  // 不變量 4：所有被 pinned 的產出永遠存在於 existingArts，絕不被 GC 誤刪。
  val invPinnedArtifactSafe = pinnedArts.forall(id => existingArts.contains(id))

  // 不變量 5：只要有產出，currentArt 必存在於 existingArts 中。
  val invCurrentArtifactExists = (currentArt == 0) or existingArts.contains(currentArt)

  // 不變量 6：Worker 鎖層級無死結——任何角色絕不可在持有 roundMu 的同時持有或等待 periodicMu（除 periodic 自己依序取得 periodicMu->roundMu）。
  val invNoLockDeadlock = all {
    not(roundHolder == "round" and (periodicHolder == "round" or waitingForPeriodic.contains("round"))),
    not(roundHolder == "stop" and (periodicHolder == "stop" or waitingForPeriodic.contains("stop"))),
    not(periodicHolder == "periodic" and roundHolder == "round" and waitingForPeriodic.contains("round")),
  }

  val invAll = all {
    invNoDoubleSpendAfterLanded,
    invNoStaleWrite,
    invBudgetConservation,
    invPinnedArtifactSafe,
    invCurrentArtifactExists,
    invNoLockDeadlock,
  }

  // ---- 單元軌跡測試（確保核心場景與故障恢復皆可達且全程滿足 invAll） ----

  run crashAndRecoverTest = {
    init
      .then(claimTask)
      .then(reserveBudget)
      .then(advanceClock)
      .then(advanceClock)
      .then(advanceClock)
      .then(recoverStale)
      .then(all {
        assert(not(leased)),
        assert(reservedAmount == 0),
        assert(invAll),
        unchangedLease, unchangedCost, unchangedArt, unchangedLock,
      })
  }

  run rerunFencingAndPinGCTest = {
    init
      .then(claimTask)
      .then(reserveBudget)
      .then(providerReturns)
      .then(landAndSettle)
      .then(pinArtifact)
      .then(rerun)
      .then(claimTask)
      .then(reserveBudget)
      .then(providerReturns)
      .then(landAndSettle)
      .then(rerun)
      .then(claimTask)
      .then(rerun)
      .then(staleCommitBlocked)
      .then(all {
        assert(invAll),
        assert(pinnedArts.forall(id => existingArts.contains(id))),
        assert(committedGen == 2),
        unchangedLease, unchangedCost, unchangedArt, unchangedLock,
      })
  }
}
