import { describe, expect, it } from "vitest";

import { EVENT_TYPES, parseEvent } from "./types";

describe("parseEvent", () => {
  it("解析所有合法事件類型與預設空字串欄位", () => {
    for (const type of EVENT_TYPES) {
      expect(parseEvent(JSON.stringify({ type }))).toEqual({
        type,
        item: "",
        item_id: "",
      });
    }
  });

  it("保留合法字串可選欄位並忽略非字串欄位", () => {
    const full = parseEvent(
      JSON.stringify({
        type: "stage.status",
        item: "yt:abc123xxxxx",
        item_id: "01ABC",
        stage: "translate",
        status: "done",
        title: "Demo",
        subscription: "sub-1",
      }),
    );
    expect(full).toEqual({
      type: "stage.status",
      item: "yt:abc123xxxxx",
      item_id: "01ABC",
      stage: "translate",
      status: "done",
      title: "Demo",
      subscription: "sub-1",
    });

    const wrongTypes = parseEvent(
      JSON.stringify({
        type: "item.created",
        item: 123,
        item_id: null,
        stage: false,
        status: {},
        title: [],
        subscription: 42,
      }),
    );
    expect(wrongTypes).toEqual({
      type: "item.created",
      item: "",
      item_id: "",
    });
  });

  it("拒絕非 JSON、null、非物件或未知事件類型", () => {
    expect(parseEvent("{bad")).toBeUndefined();
    expect(parseEvent("null")).toBeUndefined();
    expect(parseEvent('"stage.status"')).toBeUndefined();
    expect(parseEvent("123")).toBeUndefined();
    expect(parseEvent(JSON.stringify({ type: "unknown.event" }))).toBeUndefined();
    expect(parseEvent(JSON.stringify({ type: 123 }))).toBeUndefined();
    expect(parseEvent(JSON.stringify({}))).toBeUndefined();
  });
});
