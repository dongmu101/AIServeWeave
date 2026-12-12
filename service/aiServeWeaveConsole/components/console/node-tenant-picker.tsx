"use client";

import * as React from "react";

import { Pager } from "@/components/console/pager";
import { ErrorState, LoadingState } from "@/components/console/states";
import { usePagedResource } from "@/components/console/use-paged-resource";
import { useResource } from "@/components/console/use-resource";
import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { parseTenants, type OperatorTenant } from "@/lib/console/contract";
import { MAX_TENANTS_PER_NODE } from "@/lib/console/node-access";

const path = "/operator/v1/tenants";

function searchNames(rows: OperatorTenant[]) {
  return Object.fromEntries(rows.map((row) => [row.id, [row.name, row.userName, row.email].join(" ")]));
}

function TenantIdentity({ id, tenant }: { id: string; tenant?: OperatorTenant }) {
  return (
    <span className="grid min-w-0 flex-1 gap-0.5 break-all text-left">
      {tenant ? <>
        <span className="text-sm font-medium">{tenant.userName || tenant.name || "—"}</span>
        <span className="text-xs text-muted-foreground">{tenant.email || "—"}</span>
        {tenant.userName && tenant.name !== tenant.userName ? <span className="text-xs text-muted-foreground">{tenant.name}</span> : null}
      </> : null}
      <span className="text-xs text-muted-foreground"><Message id="operator.nodeTenantId" /> <code>{id}</code></span>
    </span>
  );
}

// Resolve saved bindings even if their tenants are outside the current search page.
function SavedContacts({ ids, onLoad }: { ids: string; onLoad: (items: OperatorTenant[]) => void }) {
  const { data, error, reload } = useResource({
    method: "GET", surface: "operator", path, parse: parseTenants,
    query: { ids, contact: "1", limit: String(MAX_TENANTS_PER_NODE) },
  });
  React.useEffect(() => {
    if (data) onLoad(data.items);
  }, [data, onLoad]);
  return error ? <ErrorState message={error} onRetry={reload} /> : null;
}

export function TenantPicker({ excluded, tenants, pending, onNames, onChange }: {
  /** excluded labels the list as the tenants closed off rather than the tenants allowed. / excluded 表示该列表是被排除而非被允许的租户。 */
  excluded: boolean;
  tenants: string[];
  pending: boolean;
  onNames?: (found: Record<string, string>) => void;
  onChange: (tenants: string[]) => void;
}) {
  const { t } = useI18n();
  const [query, setQuery] = React.useState("");
  const [initialIds] = React.useState(() => tenants.join(","));
  const [contacts, setContacts] = React.useState<Map<string, OperatorTenant>>(() => new Map());
  const results = usePagedResource<OperatorTenant>({ path, surface: "operator", filters: { q: query.trim(), contact: "1" }, pageSize: 25, parse: parseTenants });
  const items = results.items;
  const remember = React.useCallback((rows: OperatorTenant[]) => {
    setContacts((prior) => {
      const next = new Map(prior);
      for (const row of rows) if (!next.has(row.id)) next.set(row.id, row);
      return next;
    });
    onNames?.(searchNames(rows));
  }, [onNames]);
  React.useEffect(() => {
    if (items?.length) onNames?.(searchNames(items));
  }, [items, onNames]);
  const full = tenants.length >= MAX_TENANTS_PER_NODE;

  function toggle(id: string, row?: OperatorTenant) {
    if (row && !tenants.includes(id)) setContacts((prior) => new Map(prior).set(id, row));
    onChange(tenants.includes(id) ? tenants.filter((tenant) => tenant !== id) : [...tenants, id]);
  }

  return (
    <div className="grid min-w-0 gap-3">
      {initialIds ? <SavedContacts ids={initialIds} onLoad={remember} /> : null}
      <div className="grid gap-2">
        <p className="text-sm font-medium"><Message id={excluded ? "operator.excludedTenants" : "operator.boundTenants"} /></p>
        {tenants.length === 0 ? <p className="text-sm text-muted-foreground"><Message id="operator.noBoundTenants" /></p> : (
          <ul className="grid max-h-40 gap-1 overflow-y-auto overscroll-contain">
            {tenants.map((id) => (
              <li key={id} className="min-w-0 max-w-full">
                <Button type="button" size="sm" variant="secondary" className="h-auto w-full justify-between whitespace-normal py-2 text-left" disabled={pending} aria-label={t("operator.removeTenantFromNode", { name: contacts.get(id)?.userName || contacts.get(id)?.name || id })} onClick={() => toggle(id)}>
                  <TenantIdentity id={id} tenant={contacts.get(id)} /><span aria-hidden="true">×</span>
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
      <Input aria-label={t("operator.searchTenants")} placeholder={t("operator.searchTenants")} value={query} disabled={pending} onKeyDown={(event) => { if (event.key === "Enter") event.preventDefault(); }} onChange={(event) => setQuery(event.target.value)} />
      {results.error ? <ErrorState message={results.error} onRetry={results.reload} /> : results.loading ? <LoadingState label={t("operator.loadingTenants")} rows={2} /> : (
        <>
          {items?.length ? (
            <ul className="grid max-h-64 gap-1 overflow-y-auto overscroll-contain rounded-md border p-1">
              {items.map((tenant) => {
                const checked = tenants.includes(tenant.id);
                return (
                  <li key={tenant.id}>
                    <label className="flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 hover:bg-accent has-checked:bg-accent has-disabled:cursor-default">
                      <input type="checkbox" checked={checked} disabled={pending || (full && !checked)} onChange={() => toggle(tenant.id, tenant)} className="shrink-0 accent-primary" />
                      <TenantIdentity id={tenant.id} tenant={tenant} />
                      {tenant.status !== "active" ? <Badge variant="destructive">{tenant.status}</Badge> : null}
                    </label>
                  </li>
                );
              })}
            </ul>
          ) : <p className="text-sm text-muted-foreground"><Message id="operator.noTenants" /></p>}
          <Pager resource={results} loadedCount={items?.length ?? 0} />
        </>
      )}
      {full ? <p className="text-xs text-muted-foreground"><Message id="operator.tenantsPerNodeLimit" values={{ count: MAX_TENANTS_PER_NODE }} /></p> : null}
    </div>
  );
}
