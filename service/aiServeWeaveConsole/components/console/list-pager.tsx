import { Message } from "@/components/i18n/message";
import { Button } from "@/components/ui/button";

export const PAGE_SIZE = 25;

/** ListPager bounds rendered rows within the collected snapshot.
 * ListPager 限制本次采集快照中同时渲染的行数。 */
export function ListPager({ page, count, onChange, label }: { page: number; count: number; onChange: (page: number) => void; label: string }) {
  const pages = Math.max(1, Math.ceil(count / PAGE_SIZE));
  return <nav aria-label={label} className="flex flex-wrap items-center justify-between gap-3">
    <p className="text-xs text-muted-foreground"><Message id="tenant.pageOfMatchingRecordsPerPage" values={{ value: page + 1, pages: pages, count: count, PAGE_SIZE: PAGE_SIZE }} /></p>
    <div className="flex gap-2"><Button variant="outline" size="sm" disabled={page === 0} onClick={() => onChange(page - 1)}><Message id="tenant.previousPage" /></Button><Button variant="outline" size="sm" disabled={page + 1 >= pages} onClick={() => onChange(page + 1)}><Message id="tenant.nextPage" /></Button></div>
  </nav>;
}
