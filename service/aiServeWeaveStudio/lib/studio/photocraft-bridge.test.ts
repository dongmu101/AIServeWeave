import assert from "node:assert/strict";
import { test } from "node:test";

import { PHOTOCRAFT_PROTOCOL, PhotocraftBridge, PhotocraftBridgeError } from "./photocraft-bridge.ts";

type Sent = { message: Record<string, unknown>; transfer: Transferable[] };

function harness(timeoutMs?: number) {
  const sent: Sent[] = [];
  const bridge = new PhotocraftBridge({ post: (message, transfer) => sent.push({ message: message as Record<string, unknown>, transfer }) }, { timeoutMs });
  const reply = (index: number, body: Record<string, unknown>) => bridge.receive({ pc: PHOTOCRAFT_PROTOCOL, id: sent[index].message.id, ...body });
  return { bridge, sent, reply };
}

test("replies settle the request they answer, whatever the order", async () => {
  const { bridge, sent, reply } = harness();
  const first = bridge.dispatch("image.adjustments.invert");
  const second = bridge.dispatch("filter.blur.gaussianBlur", { radius: 2 });
  assert.notEqual(sent[0].message.id, sent[1].message.id);
  reply(1, { ok: true, result: "second" });
  reply(0, { ok: true, result: "first" });
  assert.equal(await first, "first");
  assert.equal(await second, "second");
  assert.deepEqual(sent[1].message.params, { command: "filter.blur.gaussianBlur", params: { radius: 2 } });
});

test("a refusal rejects with the editor's code", async () => {
  const { bridge, reply } = harness();
  const pending = bridge.dispatch("nope");
  reply(0, { ok: false, error: { code: "command_failed", message: "unknown engine command" } });
  await assert.rejects(pending, (e: unknown) => e instanceof PhotocraftBridgeError && e.code === "command_failed");
});

test("open transfers its bytes and export returns the reply's bytes", async () => {
  const { bridge, sent, reply } = harness();
  const bytes = new ArrayBuffer(4);
  const opened = bridge.open("a.png", bytes);
  assert.equal(sent[0].message.bytes, bytes);
  assert.deepEqual(sent[0].transfer, [bytes]);
  reply(0, { ok: true, result: { warnings: [] } });
  await opened;

  const exported = bridge.export("jpeg", 80);
  assert.deepEqual(sent[1].message.params, { format: "jpeg", quality: 80 });
  const out = new ArrayBuffer(8);
  reply(1, { ok: true, result: { name: "a.jpg", mime: "image/jpeg", warnings: ["w"] }, bytes: out });
  const result = await exported;
  assert.equal(result.bytes, out);
  assert.equal(result.mime, "image/jpeg");
  assert.deepEqual(result.warnings, ["w"]);
});

test("an export reply without bytes is an error, not an empty image", async () => {
  const { bridge, reply } = harness();
  const exported = bridge.export();
  reply(0, { ok: true, result: { name: "a.png" } });
  await assert.rejects(exported, (e: unknown) => e instanceof PhotocraftBridgeError && e.code === "bad_reply");
});

test("foreign messages and unknown ids are ignored", async () => {
  const { bridge, sent, reply } = harness();
  const pending = bridge.state();
  bridge.receive({ pc: 2, id: sent[0].message.id, ok: true, result: {} });
  bridge.receive("hello");
  bridge.receive({ pc: PHOTOCRAFT_PROTOCOL, id: 999, ok: true });
  reply(0, { ok: true, result: { documents: [{ index: 0, name: "a", width: 3, height: 2, dirty: true, active: true }], active: 0 } });
  const state = await pending;
  assert.equal(state.documents[0].width, 3);
  assert.equal(state.active, 0);
});

test("ready resolves with the editor's version", async () => {
  const { bridge } = harness();
  bridge.receive({ pc: PHOTOCRAFT_PROTOCOL, event: "ready", version: "0.24.1" });
  assert.equal(await bridge.ready, "0.24.1");
});

test("greet asks hello until the editor answers, even when its ready event was missed", async () => {
  const { bridge, sent } = harness();
  const stop = bridge.greet(2);
  await new Promise((r) => setTimeout(r, 15));
  const hellos = sent.filter((s) => s.message.method === "hello");
  assert.ok(hellos.length > 1, "keeps asking while unanswered");
  bridge.receive({ pc: PHOTOCRAFT_PROTOCOL, id: hellos[hellos.length - 1].message.id, ok: true, result: { version: "0.24.1" } });
  assert.equal(await bridge.ready, "0.24.1");
  const count = sent.length;
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(sent.length, count, "stops once answered");
  stop();
});

test("silence times out and dispose rejects what is waiting", async () => {
  const { bridge } = harness(5);
  await assert.rejects(bridge.state(), (e: unknown) => e instanceof PhotocraftBridgeError && e.code === "timeout");
  const waiting = harness();
  const pending = waiting.bridge.state();
  waiting.bridge.dispose();
  await assert.rejects(pending, (e: unknown) => e instanceof PhotocraftBridgeError && e.code === "closed");
  await assert.rejects(waiting.bridge.state(), (e: unknown) => e instanceof PhotocraftBridgeError && e.code === "closed");
});
