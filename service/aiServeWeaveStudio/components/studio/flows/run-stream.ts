"use client";

import { sendToSignIn } from "@/components/studio/session-expired";
import { applyFrame, initialRunState, type RunState } from "@/lib/studio/flow-run";
import type { Run } from "@/lib/studio/flows";
import { SSEParser } from "@/lib/studio/sse";

/**
 * followRun follows the event stream of a running run until it finishes or
 * signal aborts, handing each new state to onState. A stream that ends early
 * is reopened after a growing pause, each reopening starting from a fresh
 * snapshot. It resolves with the last state, or null when the run is gone or
 * the session ended. The run view and the editor's debug runs share it.
 *
 * followRun 跟随一次运行的事件流，直到运行结束或 signal 中止，并把每个新状态交给 onState。
 * 提前结束的流在逐渐变长的停顿后重新打开，每次都从新的快照开始。返回最后的状态；运行不存在
 * 或会话结束时返回 null。运行视图与编辑器内的调试运行共用它。
 */
export async function followRun(run: Run, signal: AbortSignal, onState: (state: RunState) => void): Promise<RunState | null> {
  let current = initialRunState(run);
  let wait = 1000;
  while (!signal.aborted && !current.finished) {
    try {
      const response = await fetch(`/api/studio/runs/${run.id}/events`, { signal, cache: "no-store" });
      if (response.status === 401) {
        sendToSignIn(window.location.pathname);
        return null;
      }
      if (response.status === 404) return null;
      if (response.ok && response.body) {
        const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
        const parser = new SSEParser();
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          for (const frame of parser.push(value)) {
            current = applyFrame(current, frame);
            wait = 1000;
          }
          onState(current);
        }
      }
    } catch {
      if (signal.aborted) return current;
    }
    if (current.finished) break;
    await sleep(wait, signal);
    wait = Math.min(wait * 2, 5000);
  }
  return current;
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    signal.addEventListener("abort", () => {
      clearTimeout(timer);
      resolve();
    });
  });
}
