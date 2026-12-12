"use client";
import dynamic from "next/dynamic";
export const Design = dynamic(() => import("./workspace"), {
  ssr: false,
  loading: () => (
    <div className="grid h-dvh place-items-center bg-zinc-950 text-zinc-300">
      正在准备画布…
    </div>
  ),
});
