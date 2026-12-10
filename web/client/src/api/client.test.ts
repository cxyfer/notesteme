import i18next from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  api,
  apiPath,
  request,
  requestBlob,
  requestBlobWithHeaders,
  setUnauthorizedHandler,
} from "./client";
import { ApiError } from "./errors";

const fetchMock = vi.fn<typeof fetch>();

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
  document.cookie = "notesteme_csrf=tok%3D1; path=/";
});
afterEach(() => {
  vi.unstubAllGlobals();
  setUnauthorizedHandler(undefined);
});

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

function lastInit() {
  const call = fetchMock.mock.calls.at(-1)!;
  return {
    url: call[0] as string,
    init: call[1]!,
    headers: call[1]!.headers as Record<string, string>,
  };
}

describe("request", () => {
  it("GET 不帶 CSRF；帶 cookie 與 Accept-Language", async () => {
    fetchMock.mockResolvedValue(json(200, { ok: 1 }));
    await expect(api.get("/api/queue")).resolves.toEqual({ ok: 1 });
    const { init, headers } = lastInit();
    expect(init.credentials).toBe("same-origin");
    expect(headers["X-CSRF-Token"]).toBeUndefined();
    expect(headers["Accept-Language"]).toBe("zh-Hant");
  });

  it("非 GET 加上 X-CSRF-Token（解碼後的 cookie 值）與 JSON 本體", async () => {
    fetchMock.mockResolvedValue(json(200, { expires_at: "2026-11-23T00:00:00Z" }));
    await api.post("/api/auth/login", { body: { password: "pw" } });
    const { init, headers } = lastInit();
    expect(init.method).toBe("POST");
    expect(headers["X-CSRF-Token"]).toBe("tok=1");
    expect(headers["Content-Type"]).toBe("application/json");
    expect(init.body).toBe('{"password":"pw"}');
  });

  it("Accept-Language 跟隨 UI 語言", async () => {
    await i18next.changeLanguage("en");
    fetchMock.mockResolvedValue(json(200, {}));
    await api.get("/api/queue");
    expect(lastInit().headers["Accept-Language"]).toBe("en");
  });

  it("錯誤轉成帶 code 與 message 的 ApiError", async () => {
    fetchMock.mockResolvedValue(
      json(429, { code: "login_locked", message: "已鎖定", retry_after_s: 42 }),
    );
    const err = await api
      .post("/api/auth/login", { body: { password: "x" } })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 429, code: "login_locked", message: "已鎖定" });
    expect((err as ApiError).body.retry_after_s).toBe(42);
  });

  it("401 unauthorized 通知 handler；invalid_password 的 401 不通知", async () => {
    const onUnauth = vi.fn();
    setUnauthorizedHandler(onUnauth);
    fetchMock.mockResolvedValueOnce(json(401, { code: "unauthorized", message: "" }));
    await expect(api.get("/api/queue")).rejects.toMatchObject({ code: "unauthorized" });
    expect(onUnauth).toHaveBeenCalledOnce();
    fetchMock.mockResolvedValueOnce(json(401, { code: "invalid_password", message: "" }));
    await expect(api.post("/api/auth/login", { body: { password: "x" } })).rejects.toMatchObject({
      code: "invalid_password",
    });
    expect(onUnauth).toHaveBeenCalledOnce();
  });

  it("網路錯誤是 network_error；非 JSON 的錯誤本體是 bad_response", async () => {
    fetchMock.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await expect(api.get("/api/queue")).rejects.toMatchObject({ status: 0, code: "network_error" });
    fetchMock.mockResolvedValueOnce(
      new Response("<html>", { status: 502, statusText: "Bad Gateway" }),
    );
    await expect(api.get("/api/queue")).rejects.toMatchObject({
      status: 502,
      code: "bad_response",
    });
  });

  it("204 回傳 undefined；query 參數略過 undefined", async () => {
    fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
    await expect(
      request("DELETE", "/api/x", { query: { a: 1, b: undefined, c: "x y" } }),
    ).resolves.toBeUndefined();
    expect(lastInit().url).toBe("/api/x?a=1&c=x+y");
  });

  it("陣列的 query 參數展開成重複的參數", async () => {
    fetchMock.mockResolvedValue(json(200, {}));
    await api.get("/api/items", {
      query: { status: ["metadata:done", "normalize:failed"], q: "a" },
    });
    expect(lastInit().url).toBe("/api/items?status=metadata%3Adone&status=normalize%3Afailed&q=a");
  });

  it("FormData 本體不設 Content-Type、不轉成 JSON，仍帶 CSRF", async () => {
    fetchMock.mockResolvedValue(json(201, { items: [] }));
    const fd = new FormData();
    fd.set("profile", "p");
    await api.post("/api/items", { body: fd });
    const { init, headers } = lastInit();
    expect(init.body).toBe(fd);
    expect(headers["Content-Type"]).toBeUndefined();
    expect(headers["X-CSRF-Token"]).toBe("tok=1");
  });

  it("支援 PUT／PATCH／DELETE 捷徑、HEAD 免 CSRF、空回應與壞 JSON、AbortError 重拋", async () => {
    fetchMock.mockResolvedValueOnce(json(200, { ok: "put" }));
    await api.put("/api/settings", { body: { a: 1 } as never });
    expect(lastInit().init.method).toBe("PUT");
    expect(lastInit().headers["X-CSRF-Token"]).toBe("tok=1");

    fetchMock.mockResolvedValueOnce(json(200, { ok: "patch" }));
    await api.patch("/api/settings", { body: { b: 2 } as never });
    expect(lastInit().init.method).toBe("PATCH");

    fetchMock.mockResolvedValueOnce(new Response("", { status: 200 }));
    await expect(api.delete("/api/items/1")).resolves.toBeUndefined();
    expect(lastInit().init.method).toBe("DELETE");

    fetchMock.mockResolvedValueOnce(
      new Response(null, { status: 200, headers: { "Content-Length": "0" } }),
    );
    await expect(request("HEAD", "/api/queue")).resolves.toBeUndefined();
    expect(lastInit().headers["X-CSRF-Token"]).toBeUndefined();

    fetchMock.mockResolvedValueOnce(new Response("{not-json", { status: 200, statusText: "OK" }));
    await expect(api.get("/api/queue")).rejects.toMatchObject({
      status: 200,
      code: "bad_response",
    });

    const abortErr = new DOMException("aborted", "AbortError");
    fetchMock.mockRejectedValueOnce(abortErr);
    await expect(api.get("/api/queue")).rejects.toBe(abortErr);
  });
});

describe("requestBlob", () => {
  it("成功回傳 Blob 與標頭；POST 帶 CSRF 與 JSON、GET 不帶 CSRF", async () => {
    fetchMock.mockResolvedValueOnce(
      new Response("png-bytes", { status: 200, headers: { "X-Preview": "1" } }),
    );
    const res = await requestBlobWithHeaders("POST", "/api/ass-styles/preview", {
      body: { font: "Noto" },
    });
    expect(res.headers.get("X-Preview")).toBe("1");
    expect(res.blob.size).toBe(9);
    expect(lastInit().headers["X-CSRF-Token"]).toBe("tok=1");
    expect(lastInit().headers["Content-Type"]).toBe("application/json");
    expect(lastInit().headers["Accept"]).toBe("image/*, application/json");

    fetchMock.mockResolvedValueOnce(new Response("img", { status: 200 }));
    const blob = await requestBlob("GET", "/api/items/1/frames/1");
    expect(blob.size).toBe(3);
    expect(lastInit().headers["X-CSRF-Token"]).toBeUndefined();
  });

  it("處理 401 unauthorized、網路錯誤與 AbortError", async () => {
    const onUnauth = vi.fn();
    setUnauthorizedHandler(onUnauth);
    fetchMock.mockResolvedValueOnce(json(401, { code: "unauthorized", message: "未登入" }));
    await expect(requestBlob("GET", "/api/items/1/frames/1")).rejects.toMatchObject({
      status: 401,
      code: "unauthorized",
    });
    expect(onUnauth).toHaveBeenCalledOnce();

    fetchMock.mockRejectedValueOnce(new TypeError("offline"));
    await expect(requestBlob("GET", "/api/items/1/frames/1")).rejects.toMatchObject({
      status: 0,
      code: "network_error",
    });

    const abortErr = new DOMException("aborted", "AbortError");
    fetchMock.mockRejectedValueOnce(abortErr);
    await expect(requestBlob("GET", "/api/items/1/frames/1")).rejects.toBe(abortErr);
  });
});

describe("apiPath", () => {
  it("代入並編碼路徑參數", () => {
    expect(apiPath("/api/items/{id}/cues", { id: "yt:a/b" })).toBe("/api/items/yt%3Aa%2Fb/cues");
    expect(() => apiPath("/api/items/{id}")).toThrow();
  });
});
