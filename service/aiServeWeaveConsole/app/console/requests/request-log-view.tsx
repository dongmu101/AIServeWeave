"use client";


import { useI18n } from "@/components/i18n/provider";
import { Message } from "@/components/i18n/message";
import type { Translator } from "@/lib/i18n/translate";


import * as React from "react";
import {
  createColumnHelper,
  tableFeatures,
  useTable,
} from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import { cn } from "cn";

import { Pager } from "@/components/console/pager";
import { ErrorState, LoadingState } from "@/components/console/states";
import { usePagedResource } from "@/components/console/use-paged-resource";
import {
  useDebouncedValue,
  useUrlFilters,
} from "@/components/console/use-url-filters";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { parseRequestLogEntries, type RequestLogEntry } from "@/lib/console/contract";
import { formatDateTime } from "@/lib/console/format";

/**
 * The request search view (STATUS.md's P09/C28).
 *
 * It shares its shape with `AuditView`: filtering and paging happen on the
 * control plane, virtualization bounds the DOM, and the pager states a
 * position rather than a page count because the API sends no total. What
 * differs from an audit trail is the subject — an authenticated front-door
 * call rather than an administrative action. The operator surface also shows
 * the requested model and the tenant that made the call.
 *
 * 请求检索视图（STATUS.md 的 P09/C28）。
 *
 * 它与 `AuditView` 共用同一套结构：筛选与翻页发生在控制面，虚拟滚动限制 DOM
 * 数量，翻页控件陈述的是位置而非页数，因为 API 不发送总数。与审计线索不同的是
 * 主体——这里是一次已鉴权的前门调用，而不是一次管理操作。运维视角还显示请求模型和调用租户。
 */
const features = tableFeatures({});
const helper = createColumnHelper<typeof features, RequestLogEntry>();

/** PAGE_SIZES is what the person may ask one page to hold.
 *
 * PAGE_SIZES 是当事人可以要求单页容纳的条数。 */
const PAGE_SIZES = ["50", "100", "200"] as const;

/** ROW_HEIGHT keeps every row one line tall, so the virtualizer needs no
 * measurement pass and scrolling does not shift under the pointer.
 *
 * ROW_HEIGHT 让每一行都是一行高，这样虚拟滚动器不需要测量过程，滚动也不会在指针下
 * 发生跳动。 */
const ROW_HEIGHT = 40;

const NO_ENTRIES: RequestLogEntry[] = [];

/**
 * OUTCOMES is the closed vocabulary the Gateway writes (`httpapi.Outcome*`).
 * The filter offers exactly these, never a free-text box, because the API
 * matches an outcome exactly and a typed value outside this set would return
 * an empty page that reads as "nothing happened" rather than "no such value".
 *
 * OUTCOMES 是 Gateway 写入的封闭词汇表（`httpapi.Outcome*`）。筛选只提供这些
 * 选项，绝不是自由文本框，因为 API 对结果做精确匹配，集合之外的手打值会返回一个
 * 空页，读起来像「什么都没发生」而不是「没有这个取值」。
 */
const OUTCOMES = (t: Translator): readonly { value: string; label: string }[] => ([
  { value: "ok", label: t("tenant.succeeded") },
  { value: "invalid_request", label: t("tenant.invalidRequest") },
  { value: "unauthorized", label: t("tenant.unauthenticated") },
  { value: "forbidden", label: t("tenant.forbidden") },
  { value: "not_found", label: t("tenant.notFound_df5cca") },
  { value: "rate_limited", label: t("tenant.rateLimited") },
  { value: "internal", label: t("tenant.internalError") },
  { value: "upstream_unavailable", label: t("tenant.upstreamUnavailable") },
  { value: "error", label: t("tenant.otherErrors") },
]);

/** outcomeLabel resolves the display label for an outcome value, falling
 * back to the raw value so a build that does not yet know a newer outcome
 * still shows something rather than nothing.
 *
 * outcomeLabel 求解一个 outcome 取值对应的展示标签；找不到时回退为原始值，
 * 好让一个尚不认识某个较新取值的构建仍能显示点什么，而不是什么都不显示。 */
function outcomeLabel(value: string, t: Translator): string {
  return OUTCOMES(t).find((outcome) => outcome.value === value)?.label ?? value;
}

/** GRID_TENANT and GRID_OPERATOR are the shared column geometry for the
 * header and every row, on the tenant surface and the operator surface
 * respectively. The operator grid adds timing, model and tenant columns.
 * Both end with the widest track, the error column.
 *
 * GRID_TENANT 与 GRID_OPERATOR 分别是租户视角与运维视角下、表头与每一行共用的
 * 列几何。运维视角的网格还包含分段耗时、请求模型和租户列。两者都以最宽的错误信息列结尾。 */
const GRID_BASE =
  "minmax(9.5rem,10rem) minmax(5rem,6rem) minmax(7rem,9rem) minmax(7rem,9rem) minmax(5rem,6rem)";
const GRID_KEY = "minmax(9rem,1fr)";
const GRID_ERROR = "minmax(14rem,2fr)";
const GRID_TENANT = `${GRID_BASE} ${GRID_KEY} ${GRID_ERROR}`;
const GRID_OPERATOR = `${GRID_BASE} minmax(7rem,8rem) minmax(9rem,12rem) ${GRID_KEY} minmax(12rem,1.5fr) minmax(8rem,9rem) ${GRID_ERROR}`;

function recordedDuration(ms: number | null) {
  return ms === null ? "—" : `${ms} ms`;
}

/** errorSummary is the one-line text of a failed request's error column: the
 * model it asked for, then what it was answered with. A successful request
 * has none.
 *
 * errorSummary 是失败请求错误信息列的单行文字：先是所请求的模型，再是答复内容。
 * 成功请求没有。 */
function errorSummary(entry: RequestLogEntry): string {
  return [entry.model, entry.errorMessage || entry.errorCode].filter(Boolean).join(" · ");
}

/** RequestLogView shares paging and virtualization across the tenant and
 * operator request-search surfaces.
 *
 * RequestLogView 在租户与运维两个请求检索入口之间共用分页与虚拟滚动。 */
export function RequestLogView({ surface = "admin" }: { surface?: "admin" | "operator" }) {
  const { locale, t } = useI18n();
  const [filters, setFilters] = useUrlFilters([
    "since",
    "until",
    "status",
    "request_id",
    "tenant_id",
    "model",
    "size",
  ] as const);
  const modelForm = React.useRef<HTMLFormElement>(null);
  const [draftRequestId, setDraftRequestId] = React.useState(filters.request_id);
  const debouncedRequestId = useDebouncedValue(draftRequestId);

  React.useEffect(() => {
    if (debouncedRequestId === draftRequestId && debouncedRequestId !== filters.request_id) {
      setFilters({ request_id: debouncedRequestId });
    }
  }, [debouncedRequestId, draftRequestId, filters.request_id, setFilters]);

  React.useEffect(() => {
    modelForm.current?.reset();
  }, [filters.model]);

  const pageSize = PAGE_SIZES.includes(filters.size as (typeof PAGE_SIZES)[number])
    ? Number(filters.size)
    : 100;

  const requests = usePagedResource<RequestLogEntry>({
    path: surface === "operator" ? "/operator/v1/requests" : "/admin/v1/requests",
    surface,
    filters: {
      status: filters.status,
      request_id: filters.request_id,
      // The date inputs give a local calendar day; the API takes an instant.
      // Converting here means the window a person picked is the window the
      // server applies, rather than one shifted by their timezone.
      //
      // 日期输入给出的是本地日历上的一天，而 API 接受的是一个时刻。在这里转换，意味着
      // 当事人选定的时间窗就是服务端施加的时间窗，而不是一个被其时区平移过的窗口。
      since: startOfDay(filters.since),
      until: endOfDay(filters.until),
      ...(surface === "operator" ? { tenant_id: filters.tenant_id, model: filters.model } : {}),
    },
    pageSize,
    parse: parseRequestLogEntries,
  });

  const rows = requests.items ?? NO_ENTRIES;
  const [selected, setSelected] = React.useState<RequestLogEntry | null>(null);

  // Columns vary by surface — the model and tenant columns exist only on the operator
  // surface — so they are built per-render instead of hoisted to module
  // scope the way `audit-view.tsx`'s columns are.
  //
  // 列会随视角变化——模型和租户列只在运维视角下存在——因此这里按渲染构建列，而不是像
  // `audit-view.tsx` 的列那样提升到模块作用域。
  const columns = React.useMemo(() => {
    const base = [
      helper.accessor("createdAt", {
        header: t("tenant.time"),
        cell: (info) => formatDateTime(info.getValue(), undefined, locale),
      }),
      helper.accessor("statusCode", {
        header: t("tenant.statusCode"),
        cell: (info) => <span className="font-mono text-xs">{info.getValue()}</span>,
      }),
      helper.accessor("outcome", {
        header: t("tenant.result"),
        cell: (info) => outcomeLabel(info.getValue(), t),
      }),
      helper.accessor("endpoint", {
        header: t("tenant.endpoint"),
        cell: (info) => info.getValue(),
      }),
      helper.accessor("durationMs", {
        header: t("tenant.duration"),
        cell: (info) => `${info.getValue()} ms`,
      }),
    ];
    const key = helper.accessor("keyDisplay", {
      header: "Key",
      cell: (info) => <span className="font-mono text-xs">{info.getValue()}</span>,
    });
    const error = helper.display({
      id: "error",
      header: t("tenant.errorInfo"),
      cell: (info) => {
        const entry = info.row.original;
        if (entry.statusCode < 400) {
          return null;
        }
        const summary = surface === "operator" ? entry.errorMessage || entry.errorCode : errorSummary(entry);
        if (summary === "" && entry.errorDetail === "" && entry.model === "") {
          return null;
        }
        return (
          <button
            type="button"
            className="block w-full truncate text-left text-xs text-destructive underline-offset-2 hover:underline"
            title={summary}
            onClick={() => setSelected(entry)}
          >
            {summary || t("tenant.details")}
          </button>
        );
      },
    });
    if (surface !== "operator") {
      return helper.columns([...base, key, error]);
    }
    return helper.columns([
      ...base,
      helper.accessor("queueWaitMs", {
        header: t("tenant.queueWaitDuration"),
        cell: (info) => recordedDuration(info.getValue()),
      }),
      helper.accessor("claudeCliMs", {
        header: t("tenant.claudeCliDuration"),
        cell: (info) => recordedDuration(info.getValue()),
      }),
      key,
      helper.accessor("model", {
        header: t("tenant.requestedModel"),
        cell: (info) => {
          const model = info.getValue();
          return <span className="block truncate font-mono text-xs" title={model || undefined}>{model || "—"}</span>;
        },
      }),
      helper.accessor("tenantId", {
        header: t("tenant.tenant"),
        cell: (info) => <span className="font-mono text-xs">{info.getValue()}</span>,
      }),
      error,
    ]);
  }, [surface, t, locale]);

  const table = useTable({ features, columns, data: rows });
  const modelRows = table.getRowModel().rows;
  const grid = surface === "operator" ? GRID_OPERATOR : GRID_TENANT;
  const showResults = !requests.error && !requests.loading;
  const fillViewport = surface === "operator" && showResults;

  const scrollRef = React.useRef<HTMLDivElement>(null);
  // The virtualizer holds a live scroll subscription, so the React Compiler
  // lint refuses to memoize around it. That is a property of the library, not
  // a mistake here: this is the composition TanStack documents for virtualized
  // rows, and the alternative is rendering every row into the DOM.
  //
  // 虚拟滚动器持有一个实时的滚动订阅，因此 React Compiler 的 lint 拒绝围绕它做记忆化。
  // 这是该库的性质而不是这里的错误：这正是 TanStack 为虚拟化行所记载的组合方式，而
  // 另一种选择是把每一行都渲染进 DOM。
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer({
    count: modelRows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    getItemKey: (index) => modelRows[index]?.id ?? index,
    overscan: 12,
  });

  return (
    <div className={cn("grid grid-cols-1 gap-4", fillViewport && "h-full grid-rows-[auto_auto_minmax(12rem,1fr)_auto_auto]")}>
      <div>
        <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="tenant.requestSearch" /></h1>
        <p className="text-sm text-muted-foreground">
          {surface === "operator"
            ? t("tenant.searchRequestsAcrossTenantsForTroubleshootingAndCustomer")
            : t("tenant.redactedMetadataForThisTenantSAuthenticatedChat")}
        </p>
      </div>

      <div className="flex flex-wrap items-end gap-3">
        <div className="grid gap-1">
          <label htmlFor="requests-status" className="text-xs text-muted-foreground">
            <Message id="tenant.result" /></label>
          <Select
            value={filters.status === "" ? "all" : filters.status}
            onValueChange={(next) => {
              if (next !== null) {
                setFilters({ status: next === "all" ? "" : next });
              }
            }}
          >
            <SelectTrigger id="requests-status">
              <SelectValue>{filters.status === "" ? t("tenant.allStatuses") : outcomeLabel(filters.status, t)}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all"><Message id="tenant.allStatuses" /></SelectItem>
              {OUTCOMES(t).map((outcome) => (
                <SelectItem key={outcome.value} value={outcome.value}>
                  {outcome.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="grid gap-1">
          <label htmlFor="requests-request-id" className="text-xs text-muted-foreground">
            <Message id="tenant.requestId" /></label>
          <Input
            id="requests-request-id"
            className="w-56 font-mono text-xs"
            placeholder="req_..."
            value={draftRequestId}
            onChange={(event) => setDraftRequestId(event.target.value)}
          />
        </div>

        {surface === "operator" ? (
          <div className="grid gap-1">
            <label htmlFor="requests-tenant-id" className="text-xs text-muted-foreground">
              <Message id="tenant.tenantId" /></label>
            <Input
              id="requests-tenant-id"
              className="w-56 font-mono text-xs"
              placeholder={t("tenant.allTenants")}
              value={filters.tenant_id}
              onChange={(event) => setFilters({ tenant_id: event.target.value })}
            />
          </div>
        ) : null}

        {surface === "operator" ? (
          <form
            ref={modelForm}
            className="flex min-w-0 items-end gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              const model = new FormData(event.currentTarget).get("model");
              setFilters({ model: typeof model === "string" ? model : "" });
            }}
          >
            <div className="grid min-w-0 gap-1">
              <label htmlFor="requests-model" className="text-xs text-muted-foreground">
                <Message id="tenant.requestedModel" /></label>
              <Input
                id="requests-model"
                name="model"
                className="w-44 max-w-full font-mono text-xs"
                defaultValue={filters.model}
              />
            </div>
            <Button type="submit" variant="outline"><Message id="common.search" /></Button>
          </form>
        ) : null}

        <div className="grid gap-1">
          <label htmlFor="requests-since" className="text-xs text-muted-foreground">
            <Message id="tenant.startDateInclusive" /></label>
          <Input
            id="requests-since"
            type="date"
            className="w-40"
            value={filters.since}
            onChange={(event) => setFilters({ since: event.target.value })}
          />
        </div>

        <div className="grid gap-1">
          <label htmlFor="requests-until" className="text-xs text-muted-foreground">
            <Message id="tenant.endDateInclusive" /></label>
          <Input
            id="requests-until"
            type="date"
            className="w-40"
            value={filters.until}
            onChange={(event) => setFilters({ until: event.target.value })}
          />
        </div>

        <div className="grid gap-1">
          <label htmlFor="requests-size" className="text-xs text-muted-foreground">
            <Message id="tenant.perPage" /></label>
          <Select
            value={String(pageSize)}
            onValueChange={(next) => {
              if (next !== null) {
                setFilters({ size: next });
              }
            }}
          >
            <SelectTrigger id="requests-size">
              <SelectValue><Message id="tenant.perPage_9dfa4c" values={{ pageSize: pageSize }} /></SelectValue>
            </SelectTrigger>
            <SelectContent>
              {PAGE_SIZES.map((size) => (
                <SelectItem key={size} value={size}><Message id="tenant.records_09f864" values={{ size: size }} /></SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        {hasFilters(filters, surface) ? (
          <Button
            variant="ghost"
            onClick={() => {
              setDraftRequestId("");
              modelForm.current?.reset();
              setFilters({ status: "", request_id: "", tenant_id: "", model: "", since: "", until: "" });
            }}
          >
            <Message id="tenant.clearFilters" /></Button>
        ) : null}
      </div>

      {requests.error ? (
        <ErrorState message={requests.error} onRetry={requests.reload} />
      ) : requests.loading ? (
        <LoadingState label={t("tenant.loadingRequestRecords")} rows={6} />
      ) : (
        <div className="min-h-0 rounded-xl border bg-card" role="table" aria-label={t("tenant.requestSearchResults")}>
          <div className={cn("overflow-x-auto", fillViewport && "@container h-full")}>
            <div className={fillViewport ? "grid h-full min-w-[100rem] grid-rows-[auto_minmax(0,1fr)]" : "min-w-[80rem]"}>
              {table.getHeaderGroups().map((group) => (
                <div
                  key={group.id}
                  role="row"
                  className={cn(
                    "grid gap-2 border-b bg-muted/40 px-3 py-2 text-sm font-medium",
                    fillViewport && modelRows.length > 0 && "overflow-hidden [scrollbar-gutter:stable]",
                  )}
                  style={{ gridTemplateColumns: grid }}
                >
                  {group.headers.map((header) => (
                    <div key={header.id} role="columnheader">
                      {header.isPlaceholder ? null : (
                        <table.FlexRender header={header} />
                      )}
                    </div>
                  ))}
                </div>
              ))}

              {modelRows.length === 0 ? (
                <p className={cn("px-3 py-8 text-center text-sm text-muted-foreground", fillViewport && "max-w-[100cqw]")}>
                  {hasFilters(filters, surface)
                    ? t("tenant.noRecordsMatchTheFilters")
                    : surface === "operator" ? t("tenant.noPlatformRequestRecordsYet") : t("tenant.noRequestRecordsForThisTenantYet")}
                </p>
              ) : (
                <div
                  ref={scrollRef}
                  className={cn("overflow-y-auto", fillViewport ? "min-h-0 [scrollbar-gutter:stable]" : "max-h-[32rem]")}
                  tabIndex={0}
                  aria-label={t("tenant.scrollableRequestRecordList")}
                >
                  <div
                    className="relative"
                    style={{ height: virtualizer.getTotalSize() }}
                  >
                    {virtualizer.getVirtualItems().map((item) => {
                      const row = modelRows[item.index];
                      if (!row) {
                        return null;
                      }
                      return (
                        <div
                          key={row.id}
                          role="row"
                          data-index={item.index}
                          className="absolute inset-x-0 grid items-center gap-2 border-b px-3 text-sm"
                          style={{
                            height: ROW_HEIGHT,
                            transform: `translateY(${item.start}px)`,
                            gridTemplateColumns: grid,
                          }}
                        >
                          {row.getAllCells().map((cell) => (
                            <div
                              key={cell.id}
                              role="cell"
                              className="min-w-0 truncate"
                            >
                              <table.FlexRender cell={cell} />
                            </div>
                          ))}
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {showResults ? (
        <Pager resource={requests} loadedCount={rows.length} />
      ) : null}

      <Dialog open={selected !== null} onOpenChange={(open) => { if (!open) setSelected(null); }}>
        {selected ? <RequestErrorDetails entry={selected} /> : null}
      </Dialog>

      <p className="text-xs text-muted-foreground"><Message id="tenant.filteringAndPaginationAreHandledByTheControl_d6754f" values={{ value: surface === "operator" ? t("tenant.allPlatformRequestRecords") : t("tenant.allRecordsForTheCurrentTenantFromThe") }} /></p>
    </div>
  );
}

/** RequestErrorDetails shows everything recorded about one failed request.
 * Each value is shown whole and selectable, so it can be copied into a
 * search or a ticket.
 *
 * RequestErrorDetails 展示一条失败请求记录下的全部信息。每个值完整显示且可选中，
 * 便于复制到检索或工单中。 */
function RequestErrorDetails({ entry }: { entry: RequestLogEntry }) {
  const { t } = useI18n();
  const fields: { label: string; value: string }[] = [
    { label: t("tenant.requestId"), value: entry.requestId },
    { label: t("tenant.requestedModel"), value: entry.model },
    { label: t("tenant.errorCode"), value: entry.errorCode },
    { label: t("tenant.errorMessage"), value: entry.errorMessage },
    { label: t("tenant.errorDetail"), value: entry.errorDetail },
  ];
  return (
    <DialogContent className="sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle><Message id="tenant.requestErrorDetails" /></DialogTitle>
        <DialogDescription>
          {entry.statusCode} · {entry.endpoint}
        </DialogDescription>
      </DialogHeader>
      <dl className="grid gap-3">
        {fields.filter((field) => field.value !== "").map((field) => (
          <div key={field.label} className="grid gap-1">
            <dt className="text-xs text-muted-foreground">{field.label}</dt>
            <dd className="whitespace-pre-wrap break-all rounded-md bg-muted/40 p-2 font-mono text-xs">{field.value}</dd>
          </div>
        ))}
      </dl>
    </DialogContent>
  );
}

/** hasFilters reports whether anything is narrowing the list, so an empty page
 * can say which kind of empty it is.
 *
 * hasFilters 报告是否有条件正在收窄列表，好让一页空结果能说清自己是哪一种空。 */
function hasFilters(filters: Record<string, string>, surface: "admin" | "operator"): boolean {
  return (
    filters.status !== "" ||
    filters.request_id !== "" ||
    filters.since !== "" ||
    filters.until !== "" ||
    (surface === "operator" && (filters.tenant_id !== "" || filters.model !== ""))
  );
}

/**
 * startOfDay and endOfDay turn a local calendar day into the instants the API
 * takes. `since` is inclusive and `until` is exclusive there, so an end date
 * becomes the start of the following day — otherwise picking the same day for
 * both would select an empty window, and the server would rightly refuse it.
 *
 * startOfDay 与 endOfDay 把本地日历上的一天转换成 API 所接受的时刻。那边 `since` 含
 * 端点而 `until` 不含，因此结束日期会变成次日零点——否则两端选同一天就会得到一个空窗口，
 * 而服务端理应拒绝它。
 */
function startOfDay(day: string): string {
  if (day === "") {
    return "";
  }
  const parsed = new Date(`${day}T00:00:00`);
  return Number.isNaN(parsed.getTime()) ? "" : parsed.toISOString();
}

function endOfDay(day: string): string {
  if (day === "") {
    return "";
  }
  const parsed = new Date(`${day}T00:00:00`);
  if (Number.isNaN(parsed.getTime())) {
    return "";
  }
  parsed.setDate(parsed.getDate() + 1);
  return parsed.toISOString();
}
