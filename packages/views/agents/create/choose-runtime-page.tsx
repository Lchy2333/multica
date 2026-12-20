"use client";

import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, Search } from "@multica/ui/icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { agentBuilderSessionListOptions } from "@multica/core/agents";
import { useFeatureEnabled } from "@multica/core/config";
import { CALLER_RUNTIME_BINDING_FLAG } from "@multica/core/feature-flags";
import { providerDisplayName } from "@multica/core/runtimes";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { qoderOptions } from "@multica/core/runtimes/qoder";
import { runtimeKeys, runtimeListOptions } from "@multica/core/runtimes/queries";
import { memberListOptions } from "@multica/core/workspace/queries";
import { isImeComposing } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { Kbd } from "@multica/ui/components/ui/kbd";
import { useBackOrReplace, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { ConnectRemoteDialog } from "../../runtimes/components/connect-remote-dialog";
import { RemoteRuntimeDialog } from "../../runtimes/components/remote-runtime-dialog";
import { QODER_RUNTIME_LOCATOR } from "../../runtimes/components/qoder-detail-page";
import { buildRuntimeMachines } from "../../runtimes/components/runtime-machines";
import { callerProviderOptions, callerProviderParam } from "./caller-providers";
import { CreateFlowFooter } from "./create-agent-footer";
import { AgentCreateShell } from "./create-shell";
import { buildRuntimeChoiceGroups, type HarnessOption } from "./runtime-choice";
import { RuntimeChoiceList, qoderChoiceState } from "./runtime-choice-list";
import { createPathWithParams } from "./squad-param";
import { UnfinishedDraftsBanner } from "./unfinished-drafts";

type Selection = { kind: "runtime"; runtimeId: string } | { kind: "qoder" } | null;

/** How often a starting Qoder runtime is re-fetched while this screen shows it. */
const QODER_REGISTER_POLL_MS = 3_000;

export interface ChooseRuntimePageProps {
  /** Desktop-only: the daemon running on this device. */
  localDaemonId?: string | null;
  localMachineName?: string | null;
  /** Desktop-only: this device can run harnesses, even before any registered. */
  hasLocalMachine?: boolean;
  /** The bundled daemon is starting and has not registered yet. */
  bootstrapping?: boolean;
}

/**
 * Step 1 of agent creation: where the agent runs. Everything after this step
 * depends on the answer (which models exist, whether skills apply), so the
 * runtime is chosen before anything is typed.
 */
export function ChooseRuntimePage({
  localDaemonId = null,
  localMachineName = null,
  hasLocalMachine = false,
  bootstrapping = false,
}: ChooseRuntimePageProps = {}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const backOrReplace = useBackOrReplace();
  const squadId = navigation.searchParams.get("squad");
  const runtimeParam = navigation.searchParams.get("runtime");
  const reducedMotion = useReducedMotion();
  const callerEnabled = useFeatureEnabled(CALLER_RUNTIME_BINDING_FLAG);
  const initialProvider = callerProviderParam(navigation.searchParams.get("provider"));
  const [bindingMode, setBindingMode] = useState<"fixed" | "caller">(initialProvider ? "caller" : "fixed");
  const [callerProvider, setCallerProvider] = useState<string | null>(initialProvider);
  const caller = callerEnabled && bindingMode === "caller";
  const currentUserId = useAuthStore((state) => state.user?.id ?? null);

  const { data: runtimes = [], isLoading: runtimesLoading } = useQuery(
    runtimeListOptions(wsId),
  );
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: qoderConnection } = useQuery(qoderOptions(wsId));
  const { data: sessions = [] } = useQuery(agentBuilderSessionListOptions(wsId));

  const groups = useMemo(() => {
    const machines = buildRuntimeMachines(runtimes, {
      now: Date.now(),
      localDaemonId,
      localMachineName,
      currentUserId,
      ensureLocalMachine: hasLocalMachine,
    });
    return buildRuntimeChoiceGroups(machines, currentUserId);
  }, [runtimes, localDaemonId, localMachineName, currentUserId, hasLocalMachine]);

  const member = members.find((m) => m.user_id === currentUserId);
  const canManage = member?.role === "owner" || member?.role === "admin";
  const ownerName = (ownerId: string | null) =>
    members.find((m) => m.user_id === ownerId)?.name ?? null;

  const qoder = qoderConnection ?? null;
  const qoderRuntime = groups.qoderRuntime;
  const qoderState = qoder
    ? qoderChoiceState(qoder, qoderRuntime?.status === "online")
    : null;

  const [selection, setSelection] = useState<Selection>(null);
  const [query, setQuery] = useState("");
  const [showConnectRemote, setShowConnectRemote] = useState(false);
  const [qoderDialogOpen, setQoderDialogOpen] = useState(false);
  const [selectQoderWhenReady, setSelectQoderWhenReady] = useState(false);
  const searchRef = useRef<HTMLInputElement>(null);

  const options = useMemo(() => {
    const byId = new Map<string, { option: HarnessOption; where: string }>();
    for (const device of [...(groups.local ? [groups.local] : []), ...groups.remotes]) {
      for (const option of device.harnesses) {
        byId.set(option.runtime.id, { option, where: device.machine.title });
      }
    }
    const cloudTitle = t(($) => $.creation_studio.runtime_step.groups.cloud);
    for (const option of groups.cloud) {
      byId.set(option.runtime.id, { option, where: cloudTitle });
    }
    return byId;
  }, [groups, t]);

  // `?runtime=` comes back from step 2's "change runtime" and from the Qoder
  // card on the runtimes page; it preselects once the list can resolve it.
  const seeded = useRef(false);
  useEffect(() => {
    if (seeded.current || runtimesLoading) return;
    seeded.current = true;
    if (!runtimeParam) return;
    if (qoderRuntime?.id === runtimeParam) setSelection({ kind: "qoder" });
    else if (options.has(runtimeParam)) {
      setSelection({ kind: "runtime", runtimeId: runtimeParam });
    }
  }, [runtimeParam, runtimesLoading, options, qoderRuntime]);

  useEffect(() => {
    if (caller) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "/" || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, textarea, [contenteditable='true']")) return;
      event.preventDefault();
      searchRef.current?.focus();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [caller]);

  // A fresh connection registers its runtime asynchronously; keep the list
  // current while Qoder starts, and select it once it can take tasks.
  useEffect(() => {
    if (qoderState !== "starting") return;
    const timer = setInterval(() => {
      void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
    }, QODER_REGISTER_POLL_MS);
    return () => clearInterval(timer);
  }, [qoderState, qc, wsId]);

  useEffect(() => {
    if (!selectQoderWhenReady) return;
    if (qoderState === "ready") {
      setSelectQoderWhenReady(false);
      setSelection({ kind: "qoder" });
    } else if (qoderState === "error" || qoderState === "stopped") {
      setSelectQoderWhenReady(false);
    }
  }, [selectQoderWhenReady, qoderState]);

  const selected =
    selection?.kind === "runtime" ? options.get(selection.runtimeId) ?? null : null;
  const nextRuntimeId =
    selection?.kind === "qoder"
      ? qoderState === "ready"
        ? qoderRuntime?.id ?? null
        : null
      : selected && selected.option.runtime.status === "online"
        ? selected.option.runtime.id
        : null;

  const canContinue = caller ? !!callerProvider : !!nextRuntimeId;
  const goNext = () => {
    if (!canContinue) return;
    navigation.push(
      createPathWithParams(paths.newAgentManual(), {
        squad: squadId,
        runtime: caller ? null : nextRuntimeId,
        provider: caller ? callerProvider : null,
      }),
    );
  };

  const resumeSession = (sessionId: string) =>
    navigation.push(
      createPathWithParams(paths.newAgentAiSession(sessionId), { squad: squadId }),
    );

  const summary = caller
    ? callerProvider && providerDisplayName(callerProvider)
    : selection?.kind === "qoder"
      ? "Qoder Cloud Agents"
      : selected
        ? `${selected.option.label} · ${selected.where}`
        : null;

  return (
    <AgentCreateShell
      title={
        squadId
          ? t(($) => $.creation_studio.squad_title)
          : t(($) => $.creation_studio.title)
      }
      step={t(($) => $.creation_studio.steps.runtime)}
      stepIndex={1}
      onClose={() => backOrReplace(paths.agents())}
    >
      <main className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-3xl px-5 py-8 sm:px-8">
          <div className="flex flex-wrap items-center justify-between gap-4">
            <h2 className="min-w-0 text-balance text-title font-semibold tracking-tight">
              {t(($) => $.creation_studio.runtime_step.title)}
            </h2>
            {!caller && <div className="relative w-full sm:w-60">
              <Search
                aria-hidden="true"
                className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
              />
              <Input
                ref={searchRef}
                type="search"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                onKeyDown={(event) => {
                  if (isImeComposing(event)) return;
                  if (event.key === "Escape") setQuery("");
                }}
                placeholder={t(($) => $.creation_studio.runtime_step.search_placeholder)}
                aria-label={t(($) => $.creation_studio.runtime_step.search_placeholder)}
                className="h-8 pl-8 pr-8"
              />
              <Kbd aria-hidden="true" compact className="absolute right-2 top-1/2 -translate-y-1/2">
                /
              </Kbd>
            </div>}
          </div>

          {callerEnabled && (
            <div className="mt-5 flex flex-wrap gap-2" role="group" aria-label={t(($) => $.runtime_binding.label)}>
              <Button type="button" variant={caller ? "outline" : "secondary"} aria-pressed={!caller} onClick={() => setBindingMode("fixed")}>
                {t(($) => $.runtime_binding.fixed)}
              </Button>
              <Button type="button" variant={caller ? "secondary" : "outline"} aria-pressed={caller} onClick={() => setBindingMode("caller")}>
                {t(($) => $.runtime_binding.caller)}
              </Button>
            </div>
          )}

          {sessions.length > 0 ? (
            <div className="mt-6">
              <UnfinishedDraftsBanner sessions={sessions} onResume={resumeSession} />
            </div>
          ) : null}

          <motion.div
            key={caller ? "caller" : "fixed"}
            className="mt-5"
            initial={callerEnabled && !reducedMotion ? { opacity: 0 } : false}
            animate={{ opacity: 1 }}
            transition={{ duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
          >
            {caller ? (
              <div className="space-y-2 rounded-lg border bg-card p-4">
                <label htmlFor="caller-runtime-provider" className="text-label font-medium">
                  {t(($) => $.runtime_binding.provider)}
                </label>
                <Select<string> items={callerProviderOptions} value={callerProvider} onValueChange={setCallerProvider}>
                  <SelectTrigger id="caller-runtime-provider" className="w-full sm:w-72">
                    <SelectValue placeholder={t(($) => $.runtime_binding.choose_provider)} />
                  </SelectTrigger>
                  <SelectContent>
                    {callerProviderOptions.map(({ value, label }) => (
                      <SelectItem key={value} value={value}>{label}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <p className="text-caption text-muted-foreground">{t(($) => $.runtime_binding.caller_hint)}</p>
              </div>
            ) : <RuntimeChoiceList
              local={groups.local}
              localAvailable={hasLocalMachine}
              localStarting={bootstrapping}
              remotes={groups.remotes}
              hiddenRemoteCount={groups.hiddenRemoteCount}
              cloud={groups.cloud}
              qoder={qoder}
              qoderState={qoderState}
              qoderSelected={selection?.kind === "qoder"}
              selectedRuntimeId={selection?.kind === "runtime" ? selection.runtimeId : null}
              query={query}
              currentUserId={currentUserId}
              canManage={canManage}
              ownerName={ownerName}
              onSelect={(runtimeId) =>
                setSelection((current) =>
                  current?.kind === "runtime" && current.runtimeId === runtimeId
                    ? null
                    : { kind: "runtime", runtimeId },
                )
              }
              onSelectQoder={() =>
                setSelection((current) => (current?.kind === "qoder" ? null : { kind: "qoder" }))
              }
              onConnectQoder={() => setQoderDialogOpen(true)}
              onManageQoder={() =>
                navigation.push(paths.runtimeDetail(QODER_RUNTIME_LOCATOR))
              }
              onAddRemote={() => setShowConnectRemote(true)}
            />}
          </motion.div>
        </div>
      </main>
      <CreateFlowFooter
        stepIndex={1}
        status={
          summary ? (
            <p className="min-w-0 truncate text-caption text-muted-foreground">
              {t(($) => $.creation_studio.runtime_step.footer_selected)}{" "}
              <span className="font-medium text-foreground">{summary}</span>
            </p>
          ) : null
        }
      >
        <Button variant="ghost" onClick={() => backOrReplace(paths.agents())}>
          {t(($) => $.creation_studio.runtime_step.cancel)}
        </Button>
        <Button disabled={!canContinue} onClick={goNext}>
          {t(($) => $.creation_studio.runtime_step.next)}
          <ChevronRight aria-hidden="true" className="size-3.5" />
        </Button>
      </CreateFlowFooter>
      {showConnectRemote ? (
        <ConnectRemoteDialog onClose={() => setShowConnectRemote(false)} />
      ) : null}
      {qoderDialogOpen ? (
        <RemoteRuntimeDialog
          onConnected={() => setSelectQoderWhenReady(true)}
          onClose={() => setQoderDialogOpen(false)}
        />
      ) : null}
    </AgentCreateShell>
  );
}
