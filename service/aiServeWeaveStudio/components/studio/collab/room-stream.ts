"use client";

import * as React from "react";

import { sendToSignIn } from "@/components/studio/session-expired";
import { applyRoomFrame, type RoomView } from "@/lib/studio/collab";
import { SSEParser } from "@/lib/studio/sse";

/**
 * followRoom keeps a room's view up to date until signal aborts or the room
 * is deleted. The Gateway ends a stream after a while, and one may break off;
 * either way another is opened, which starts from the room as it is then.
 *
 * followRoom 让房间视图保持最新，直到 signal 中止或房间被删除。Gateway 会在一段时间后结束
 * 流，流也可能中断；两种情况都会打开新的流，并从房间当时的状态开始。
 */
export async function followRoom(id: string, signal: AbortSignal, update: React.Dispatch<React.SetStateAction<RoomView>>, onConnected: (ok: boolean) => void): Promise<void> {
  let wait = 1000;
  while (!signal.aborted) {
    try {
      const response = await fetch(`/api/studio/collab/rooms/${id}/stream`, { signal, cache: "no-store" });
      if (response.status === 401) return sendToSignIn(window.location.pathname);
      if (response.status === 404) return update((view) => ({ ...view, deleted: true }));
      if (response.ok && response.body) {
        const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
        const parser = new SSEParser();
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          const frames = parser.push(value);
          if (frames.length === 0) continue;
          wait = 1000;
          onConnected(true);
          update((view) => frames.reduce(applyRoomFrame, view));
          if (frames.some((frame) => frame.event === "deleted")) return;
        }
      }
    } catch {
      if (signal.aborted) return;
    }
    onConnected(false);
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, wait);
      signal.addEventListener("abort", () => { clearTimeout(timer); resolve(); }, { once: true });
    });
    wait = Math.min(wait * 2, 10_000);
  }
}
