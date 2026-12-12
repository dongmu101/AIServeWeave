import assert from "node:assert/strict";
import test from "node:test";
import { blank, editRegion, ensureScene, snap, validSize } from "./design.ts";

test("an 8K corner selection keeps native pixels and includes its edges", () => {
  const b = { x: 7872, y: 4210, w: 320, h: 398 };
  const r = editRegion(8192, 4608, b);
  assert.equal(r.scaled, false);
  assert.deepEqual([r.width, r.height], [r.w, r.h]);
  assert.equal(r.x + r.w, 8192);
  assert.equal(r.y + r.h, 4608);
  assert.ok(r.x <= b.x && r.y <= b.y);
});
test("mask request bounds pad small or narrow selections and flag oversized crops", () => {
  for (const [w, h] of [
    [1, 1],
    [8000, 10],
    [128, 8400],
    [8192, 8192],
    [2048, 2048],
    [32, 40],
  ]) {
    const r = editRegion(w, h, { x: 0, y: 0, w, h });
    assert.ok(r.width * r.height >= 250000 && r.width * r.height <= 4194304);
    assert.ok(Math.max(r.width, r.height) <= 8 * Math.min(r.width, r.height));
    assert.equal(
      r.scaled,
      w * h > 4194304 || Math.max(w, h) > Math.sqrt(8 * 4194304),
    );
    assert.ok(r.w >= w && r.h >= h);
  }
});
test("scene guard and alignment use document pixels", () => {
  assert.throws(() => ensureScene({ ...blank(), width: NaN }));
  assert.equal(validSize(16384, 16384), false);
  assert.equal(snap(451, 100, 1000, 5), 450);
  assert.equal(snap(895, 100, 1000, 5), 895);
  assert.equal(snap(-2, 100, 1000, 5), 0);
});
