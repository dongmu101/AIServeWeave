"use client";

import { useState } from "react";
import { WrenchIcon } from "lucide-react";
import { toast } from "sonner";

import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { buildMaintenanceCommands } from "@/lib/console/agent-install";

export function AgentMaintenanceDialog() {
  const { t } = useI18n();
  const [os, setOS] = useState<"ubuntu" | "macos">("ubuntu");
  const [base, setBase] = useState<string | null>(null);
  const commands = buildMaintenanceCommands(base ?? "", os);

  async function copy(command: string) {
    try {
      await navigator.clipboard.writeText(command);
      toast.success(t("install.copied"));
    } catch {
      toast.error(t("common.copyFailedSelectTheTextManually"));
    }
  }

  return <Dialog onOpenChange={open => {
    if (open && base === null) setBase(window.location.protocol === "https:" ? window.location.origin : "");
  }}>
    <DialogTrigger render={<Button variant="outline" className="h-auto max-w-full whitespace-normal" />}>
      <WrenchIcon aria-hidden /><Message id="install.maintenance" />
    </DialogTrigger>
    <DialogContent className="grid-cols-1 sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle><Message id="install.maintenance" /></DialogTitle>
        <DialogDescription><Message id="install.maintenanceNote" /></DialogDescription>
      </DialogHeader>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label className="grid gap-1.5"><Message id="install.os" />
          <select className="h-9 w-full rounded-md border bg-background px-2" value={os}
            onChange={event => setOS(event.target.value === "macos" ? "macos" : "ubuntu")}>
            <option value="ubuntu">{t("install.osUbuntu")}</option>
            <option value="macos">{t("install.osMacos")}</option>
          </select>
        </label>
        <label className="grid gap-1.5"><Message id="install.platformUrl" />
          <Input type="url" placeholder="https://www.open7x.com" value={base ?? ""} onChange={event => setBase(event.target.value)} aria-invalid={!commands} />
        </label>
      </div>
      {commands ? (["upgrade", "uninstall"] as const).map(action =>
        <section key={action} className="grid grid-cols-1 gap-2" aria-labelledby={`agent-${action}`}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 id={`agent-${action}`} className="font-semibold"><Message id={action === "upgrade" ? "install.upgrade" : "install.uninstall"} /></h3>
            <Button variant="outline" size="sm" onClick={() => copy(commands[action])}><Message id="install.copy" /></Button>
          </div>
          <pre tabIndex={0} className="select-all rounded-md border bg-muted p-3 text-xs whitespace-pre-wrap break-all">{commands[action]}</pre>
        </section>
      ) : <p role="alert" className="text-sm text-destructive"><Message id="install.invalidPlatform" /></p>}
    </DialogContent>
  </Dialog>;
}
