import assert from "node:assert/strict";
import { test } from "node:test";

import { addEvents, applyRoomFrame, draftProblem, eventText, latestFiles, parseRooms, parseRoomState, ROLE_TEMPLATES, validMemberName, type RoomEvent, type RoomView } from "./collab.ts";
import { SSEParser } from "./sse.ts";

const STATE = {
  room: { id: "crm_1", name: "加法", goal: "g", status: "active", token_limit: 10, tokens_used: 1, updated_at: "2026-12-29T00:00:00Z" },
  members: [{ name: "开发", role: "r", model: "m", status: "working" }],
  tasks: [{ number: 1, title: "t", status: "doing", assignee: "开发", created_by: "开发", version: 2 }],
};
const event = (seq: number, more: Partial<RoomEvent> = {}): RoomEvent => ({ seq, kind: "message", from: "开发", to: "", task: 0, detail: "", text: "", turnId: "", file: null, at: "", ...more });
const view = (events: RoomEvent[] = []): RoomView => ({ state: parseRoomState(STATE), events, live: {}, deleted: false });

test("a room and its parts are read, and an unknown shape is refused", () => {
  const state = parseRoomState(STATE);
  assert.equal(state.members[0].status, "working");
  assert.deepEqual(state.tasks[0].dependsOn, []);
  assert.equal(parseRooms({ data: [STATE.room] })[0].tokenLimit, 10);
  assert.throws(() => parseRoomState({ room: STATE.room, members: [{}] }));
  assert.throws(() => parseRooms({ data: "x" }));
});

test("the stream replaces the room, adds events and follows a turn's text until it ends", () => {
  const frames = new SSEParser().push(
    `event: text\ndata: {"turn_id":"ctn_1","member":"开发","offset":0,"text":"你"}\n\n` +
      `event: text\ndata: {"turn_id":"ctn_1","member":"开发","offset":3,"text":"好"}\n\n` +
      `event: room\ndata: {"room":1}\n\n`
  );
  let next = frames.reduce(applyRoomFrame, view());
  assert.equal(next.live.ctn_1.text, "你好");
  assert.equal(next.state.room.name, "加法");
  next = applyRoomFrame(next, { event: "text", data: { turn_id: "ctn_1", member: "开发", offset: 0, text: "你好吗" } });
  assert.equal(next.live.ctn_1.text, "你好吗");
  next = applyRoomFrame(next, { event: "events", data: { events: [{ seq: 1, kind: "turn", from: "开发", detail: "succeeded", turn_id: "ctn_1" }] } });
  assert.deepEqual(next.live, {});
  assert.equal(next.events.length, 1);
  assert.equal(applyRoomFrame(next, { event: "deleted", data: {} }).deleted, true);
});

test("events merge without repeats, and a gap drops what came before it", () => {
  const seqs = (v: RoomView) => v.events.map((e) => e.seq);
  assert.deepEqual(seqs(addEvents(view([event(3), event(4)]), [event(4), event(5)])), [3, 4, 5]);
  assert.deepEqual(seqs(addEvents(view([event(3), event(4)]), [event(1), event(2)])), [1, 2, 3, 4]);
  assert.deepEqual(seqs(addEvents(view([event(3), event(4)]), [event(9)])), [9]);
});

test("only the newest code of each member is listed", () => {
  const file = (id: string, kind: string) => ({ id, name: id, kind, size: 1 });
  const events = [event(1, { file: file("a", "snapshot") }), event(2, { file: file("b", "attachment") }), event(3, { file: file("c", "snapshot") }), event(4)];
  assert.deepEqual(latestFiles(events).map((e) => e.file?.id), ["c", "b"]);
});

test("events are told in fixed wording", () => {
  assert.equal(eventText(event(1, { kind: "task", detail: "handoff", task: 1, to: "测试" })), "开发 交接了任务 #1，交给测试");
  assert.equal(eventText(event(1, { kind: "task", from: "", detail: "blocked", task: 1, text: "node_lost" })), "任务受阻 #1：执行节点断开，结果未知，需要你决定是否重试");
  assert.equal(eventText(event(1, { kind: "turn", detail: "failed", text: "secret upstream words" })), "开发 停下了：执行失败");
});

test("a draft is checked the way the server does", () => {
  const draft = { name: "n", goal: "g", tokenLimit: 1, members: ROLE_TEMPLATES.map((t) => ({ ...t, model: "m" })) };
  assert.equal(draftProblem(draft), "");
  assert.match(draftProblem({ ...draft, members: draft.members.slice(0, 1) }), /至少/);
  assert.match(draftProblem({ ...draft, members: [draft.members[0], draft.members[0]] }), /重复/);
  assert.match(draftProblem({ ...draft, members: [draft.members[0], { ...draft.members[1], model: "" }] }), /模型/);
  assert.match(draftProblem({ ...draft, tokenLimit: 0.5 }), /上限/);
  for (const [name, ok] of [["开发-1", true], ["a_b", true], ["Human", false], ["-a", false], ["a b", false], ["", false], ["x".repeat(33), false]] as const) assert.equal(validMemberName(name), ok, name);
});
