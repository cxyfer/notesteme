#!/usr/bin/env python3
"""Z3 SMT 形式化驗證：Client 與 Hub 權限／驗證／CSRF／/mcp 存取控制策略。

直接對齊以下實作與規格：
  - internal/api/middleware.go（authMiddleware：Bearer／Session／Proxy／OIDC／CSRF／/mcp）
  - internal/auth/proxy.go（ProxyUser：僅 trusted_proxies 且單值合法標頭才被信任）
  - internal/hub/hubauth/permissions.go（群組權限聯集、admin 展開、PAT ∩ AccountPermissions、session_only）

所有安全性質皆以「存在反例 => SAT；反例不存在 => UNSAT（證明成立）」進行機械化證明。
"""

from __future__ import annotations

import sys
from z3 import And, Bool, Bools, Const, Datatype, If, Implies, Not, Or, Solver, unsat


def prove(name: str, solver: Solver, violation) -> None:
    solver.push()
    solver.add(violation)
    res = solver.check()
    if res != unsat:
        model = solver.model()
        print(f"FAIL [{name}]: 找到安全性質反例：\n{model}", file=sys.stderr)
        sys.exit(1)
    solver.pop()
    print(f"PROVED (UNSAT) {name}")


def verify_client_auth_policy() -> None:
    PathKind = Datatype("PathKind")
    PathKind.declare("public")
    PathKind.declare("api")
    PathKind.declare("mcp")
    PathKind = PathKind.create()

    SessionMethod = Datatype("SessionMethod")
    SessionMethod.declare("none")
    SessionMethod.declare("password")
    SessionMethod.declare("proxy")
    SessionMethod.declare("oidc")
    SessionMethod = SessionMethod.create()

    path = Const("path", PathKind)
    method_safe = Bool("method_safe")  # GET / HEAD / OPTIONS

    # Bearer 憑證
    has_bearer = Bool("has_bearer")
    bearer_valid = Bool("bearer_valid")
    bearer_has_scope = Bool("bearer_has_scope")

    # Cookie session
    has_session_cookie = Bool("has_session_cookie")
    session_valid = Bool("session_valid")
    cookie_method = Const("cookie_method", SessionMethod)

    # 反向代理驗證（AUTH-R12~R15）
    proxy_enabled = Bool("proxy_enabled")
    from_trusted_proxy = Bool("from_trusted_proxy")
    proxy_header_present = Bool("proxy_header_present")
    proxy_header_valid = Bool("proxy_header_valid")  # 單值、<=256B、合法 UTF-8、無控制字元
    proxy_user_allowed = Bool("proxy_user_allowed")

    # CSRF（AUTH-R5）
    csrf_valid = Bool("csrf_valid")

    # 模型化 internal/auth/proxy.go: ProxyUser(...)
    trusted_proxy_user = And(
        proxy_enabled,
        from_trusted_proxy,
        proxy_header_present,
        proxy_header_valid,
    )

    # 模型化 internal/api/middleware.go: authMiddleware(...)
    # 1. Public path 直接放行
    # 2. Authorization: Bearer ... 分支（不走 session／CSRF；MCP 與受保護 API 仍受 scope 約束）
    bearer_authed = And(has_bearer, bearer_valid)
    bearer_allowed = And(bearer_authed, bearer_has_scope)

    # 3. Session／Proxy 分支（僅在沒有 Authorization header 時進入）
    existing_session = And(Not(has_bearer), has_session_cookie, session_valid, cookie_method != SessionMethod.none)
    proxy_denied_403 = And(Not(has_bearer), trusted_proxy_user, Not(proxy_user_allowed))
    fresh_proxy_session = And(
        Not(has_bearer),
        Not(existing_session),
        trusted_proxy_user,
        proxy_user_allowed,
    )
    has_session = Or(existing_session, fresh_proxy_session)
    effective_method = If(existing_session, cookie_method, If(fresh_proxy_session, SessionMethod.proxy, SessionMethod.none))

    # AUTH-R15 / middleware.go:184：/mcp 拒絕非 password 的 session（例如 proxy、oidc）
    mcp_session_blocked = And(path == PathKind.mcp, effective_method != SessionMethod.password)

    # AUTH-R5 & AUTH-R15 / middleware.go:188-197：非安全方法必須通過 CSRF 且不可為 freshSession
    csrf_ok = Or(method_safe, And(Not(fresh_proxy_session), csrf_valid))

    session_allowed = And(
        Not(has_bearer),
        Not(proxy_denied_403),
        has_session,
        Not(mcp_session_blocked),
        csrf_ok,
    )

    request_allowed = Or(
        path == PathKind.public,
        bearer_allowed,
        session_allowed,
    )

    s = Solver()

    # 定理 1：未持有合法憑證（無合法 Bearer、無合法 Session、亦無受信任允許之 Proxy）不得存取 api 或 mcp
    no_valid_cred = And(
        Not(And(has_bearer, bearer_valid)),
        Not(And(has_session_cookie, session_valid, cookie_method != SessionMethod.none)),
        Not(And(proxy_enabled, from_trusted_proxy, proxy_header_present, proxy_header_valid, proxy_user_allowed)),
    )
    prove(
        "client.no_unauthenticated_access",
        s,
        And(path != PathKind.public, no_valid_cred, request_allowed),
    )

    # 定理 2：不受信任來源（!from_trusted_proxy）偽造代理標頭絕無法通過 proxy 登入
    prove(
        "client.no_untrusted_proxy_spoofing",
        s,
        And(
            path != PathKind.public,
            Not(has_bearer),
            Not(existing_session),
            Not(from_trusted_proxy),
            proxy_header_present,
            proxy_user_allowed,
            request_allowed,
        ),
    )

    # 定理 3：proxy 或 oidc 的 session 絕不可存取 /mcp（AUTH-R15）
    prove(
        "client.mcp_forbids_proxy_and_oidc_sessions",
        s,
        And(
            path == PathKind.mcp,
            Not(has_bearer),
            Or(effective_method == SessionMethod.proxy, effective_method == SessionMethod.oidc),
            request_allowed,
        ),
    )

    # 定理 4：任何 session 寫入請求（!method_safe）缺少有效 CSRF 或屬於 fresh_proxy_session 必被拒絕（AUTH-R5/R15）
    prove(
        "client.mutating_session_requires_csrf_and_not_fresh",
        s,
        And(
            path != PathKind.public,
            Not(has_bearer),
            Not(method_safe),
            Or(Not(csrf_valid), fresh_proxy_session),
            request_allowed,
        ),
    )

    # 定理 5：Bearer token 缺乏所需 scope 必不得存取受保護端點（AUTH-R8）
    prove(
        "client.bearer_requires_scope",
        s,
        And(
            path != PathKind.public,
            has_bearer,
            Not(bearer_has_scope),
            request_allowed,
        ),
    )

    # 定理 6：受信任代理帶來的未允許使用者必回 403，即使已帶其他 session cookie 亦不可放行（middleware.go:160）
    prove(
        "client.disallowed_proxy_user_always_rejected",
        s,
        And(
            path != PathKind.public,
            Not(has_bearer),
            trusted_proxy_user,
            Not(proxy_user_allowed),
            request_allowed,
        ),
    )


def verify_hub_auth_policy() -> None:
    # Hub 權限集合（對應 internal/hub/hubconfig）
    perms = ["read", "publish", "moderate", "admin"]
    groups = ["members", "contributors", "moderators", "admins", "orphan_deleted_group"]

    # 設定檔中各群組是否仍存在（orphan_deleted_group 不存在於設定檔）
    group_in_config = {g: Bool(f"cfg_has_{g}") for g in groups}
    # 帳號在 DB 中的成員資格（members 永遠隱含為 true）
    user_in_group = {g: Bool(f"user_in_{g}") for g in groups}
    # 群組在設定檔中的權限配置
    group_perm = {(g, p): Bool(f"gperm_{g}_{p}") for g in groups for p in perms}
    # PAT 上記錄的權限
    pat_perm = {p: Bool(f"pat_perm_{p}") for p in perms}

    is_pat, session_only_route = Bools("is_pat session_only_route")

    s = Solver()
    # 固定語意：members 必在設定檔且所有帳號皆屬於 members；orphan_deleted_group 不存在於設定檔
    s.add(group_in_config["members"])
    s.add(user_in_group["members"])
    s.add(Not(group_in_config["orphan_deleted_group"]))

    # 模型化 internal/hub/hubauth/permissions.go：
    # 1. 帳號直接持有的權限（僅來自存在於設定檔的群組）
    raw_acct = {
        p: Or(*[And(user_in_group[g], group_in_config[g], group_perm[(g, p)]) for g in groups])
        for p in perms
    }
    # 2. expand(held)：若持有 admin 則展開為全部權限
    acct_eff = {p: Or(raw_acct[p], raw_acct["admin"]) for p in perms}

    # 3. PAT 權限展開後與帳號有效權限取交集（ADR-0031 第 2 點）
    pat_expanded = {p: Or(pat_perm[p], pat_perm["admin"]) for p in perms}
    req_eff = {
        p: If(is_pat, And(pat_expanded[p], acct_eff[p]), acct_eff[p])
        for p in perms
    }

    # 4. session_only 路由拒絕 PAT（HACC A12）
    route_allowed_by_kind = Implies(session_only_route, Not(is_pat))

    # 定理 7：PAT 有效權限恆為帳號有效權限的子集（帳號失去群組權限時，PAT 立即失去）
    for p in perms:
        prove(
            f"hub.pat_subset_of_account_perm.{p}",
            s,
            And(is_pat, req_eff[p], Not(acct_eff[p])),
        )

    # 定理 8：PAT 絕無法進入 session_only 路由
    prove(
        "hub.pat_cannot_access_session_only_route",
        s,
        And(is_pat, session_only_route, route_allowed_by_kind),
    )

    # 定理 9：僅透過已從設定檔移除的孤兒群組無法取得任何權限
    only_orphan_has_admin = And(
        user_in_group["orphan_deleted_group"],
        group_perm[("orphan_deleted_group", "admin")],
        *[Not(group_perm[(g, "admin")]) for g in groups if g != "orphan_deleted_group"],
    )
    prove(
        "hub.orphan_group_grants_no_admin",
        s,
        And(only_orphan_has_admin, acct_eff["admin"]),
    )


def main() -> None:
    verify_client_auth_policy()
    verify_hub_auth_policy()
    print("OK  auth_policy.py：全部 12 條 Client／Hub 安全定理驗證通過（UNSAT）")


if __name__ == "__main__":
    main()
