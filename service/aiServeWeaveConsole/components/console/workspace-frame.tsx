import type { ReactNode } from "react";
import Link from "next/link";

import { BrandMark } from "@/components/console/brand-mark";
import { DEFAULT_SERVICE_NAME } from "@/lib/legal/entity";

/** Both workspaces keep the same gutters and scroll only below the navigation.
 * 两个工作区的页首与正文左右对齐，仅导航下方的正文滚动。 */
export function WorkspaceFrame({
  home,
  title,
  header,
  children,
}: {
  home: string;
  title: ReactNode;
  header: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex h-dvh w-full min-w-0 shrink-0 flex-col overflow-hidden bg-muted/40">
      <header className="flex h-14 shrink-0 items-center gap-1 border-b px-4 sm:gap-3">
        <Link href={home} className="flex shrink-0 items-center gap-2 whitespace-nowrap font-heading text-sm font-semibold">
          <BrandMark />
          <span className="sr-only md:not-sr-only">
            {DEFAULT_SERVICE_NAME} <span className="font-normal text-muted-foreground">{title}</span>
          </span>
        </Link>
        {header}
      </header>
      <main className="relative min-h-0 min-w-0 flex-1 overflow-y-auto px-4 py-6 wrap-anywhere">
        {children}
      </main>
    </div>
  );
}
