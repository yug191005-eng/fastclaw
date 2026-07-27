"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Clock3,
  GitBranch,
  Loader2,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  XCircle,
} from "lucide-react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  getTeamProject,
  listTeamOutbox,
  listTeamProjectEvents,
  listTeamProjects,
  retryTeamOutbox,
  transitionTeamProject,
  TeamFlowApiError,
  type AgentTeam,
  type TeamFlowEvent,
  type TeamFlowProject,
  type TeamFlowProjectDetail,
  type TeamOutboxDelivery,
} from "@/lib/api";

type OutboxFilter = "pending" | "processing" | "failed" | "delivered";
type ProjectTargetStatus = "paused" | "active" | "cancelled";

const terminalProjectStatuses = new Set(["completed", "cancelled"]);

function formatTimestamp(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : new Intl.DateTimeFormat(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

function shortID(value: string): string {
  return value.length > 16 ? `${value.slice(0, 8)}…${value.slice(-5)}` : value;
}

function statusClass(status: string): string {
  if (["accepted", "completed", "delivered"].includes(status)) return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
  if (["failed", "blocked", "interrupted", "cancelled"].includes(status)) return "border-destructive/30 bg-destructive/10 text-destructive";
  if (["running", "active", "processing", "submitted"].includes(status)) return "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300";
  if (["revision", "paused"].includes(status)) return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
  return "border-border bg-muted text-muted-foreground";
}

function StatusBadge({ status }: { status: string }) {
  return <Badge variant="outline" className={statusClass(status)}>{status}</Badge>;
}

export function TeamProjectPanel({ team }: { team: AgentTeam }) {
  const [projects, setProjects] = useState<TeamFlowProject[]>([]);
  const [selectedProjectID, setSelectedProjectID] = useState("");
  const [detail, setDetail] = useState<TeamFlowProjectDetail | null>(null);
  const [events, setEvents] = useState<TeamFlowEvent[]>([]);
  const [outbox, setOutbox] = useState<TeamOutboxDelivery[]>([]);
  const [outboxFilter, setOutboxFilter] = useState<OutboxFilter>("failed");
  const [loading, setLoading] = useState(true);
  const [action, setAction] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [refreshTick, setRefreshTick] = useState(0);
  const [cancelOpen, setCancelOpen] = useState(false);
  const eventCursor = useRef(0);
  const eventProject = useRef("");

  useEffect(() => {
    let active = true;
    setLoading(true);
    setDetail(null);
    setEvents([]);
    setOutbox([]);
    eventCursor.current = 0;
    eventProject.current = "";
    void listTeamProjects(team.id)
      .then((rows) => {
        if (!active) return;
        setProjects(rows);
        const requested = typeof window === "undefined" ? "" : new URLSearchParams(window.location.search).get("project") || "";
        setSelectedProjectID(rows.some((row) => row.id === requested) ? requested : rows[0]?.id || "");
        setError("");
      })
      .catch((reason: unknown) => {
        if (active) setError(reason instanceof Error ? reason.message : "Failed to load Team projects");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => { active = false; };
  }, [team.id]);

  useEffect(() => {
    if (!selectedProjectID) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    if (eventProject.current !== selectedProjectID) {
      eventProject.current = selectedProjectID;
      eventCursor.current = 0;
      setEvents([]);
      setDetail(null);
    }
    const refresh = async () => {
      let nextDelay = 5_000;
      try {
        const [nextDetail, newEvents, deliveries, projectRows] = await Promise.all([
          getTeamProject(team.id, selectedProjectID),
          listTeamProjectEvents(team.id, selectedProjectID, eventCursor.current),
          listTeamOutbox(team.id, { status: outboxFilter, limit: 100 }),
          listTeamProjects(team.id),
        ]);
        if (!active) return;
        setProjects(projectRows);
        setDetail(nextDetail);
        setOutbox(deliveries.filter((delivery) => delivery.projectId === selectedProjectID));
        if (newEvents.length > 0) {
          eventCursor.current = Math.max(eventCursor.current, ...newEvents.map((event) => event.sequence));
          setEvents((current) => {
            const merged = new Map(current.map((event) => [event.sequence, event]));
            newEvents.forEach((event) => merged.set(event.sequence, event));
            return [...merged.values()].sort((a, b) => a.sequence - b.sequence);
          });
        }
        setError("");
        nextDelay = terminalProjectStatuses.has(nextDetail.project.status) ? 15_000 : 4_000;
      } catch (reason) {
        if (active) setError(reason instanceof Error ? reason.message : "Failed to refresh workflow");
      } finally {
        if (active) timer = setTimeout(refresh, nextDelay);
      }
    };
    void refresh();
    return () => {
      active = false;
      if (timer) clearTimeout(timer);
    };
  }, [outboxFilter, refreshTick, selectedProjectID, team.id]);

  const agentNames = useMemo(() => new Map([
    [team.manager.id, team.manager.name],
    [team.leader.id, team.leader.name],
    ...team.workers.map((worker) => [worker.id, worker.name] as [string, string]),
  ]), [team]);

  const dependenciesByTask = useMemo(() => {
    const result = new Map<string, string[]>();
    for (const dependency of detail?.dependencies || []) {
      result.set(dependency.taskId, [...(result.get(dependency.taskId) || []), dependency.dependsOnTaskId]);
    }
    return result;
  }, [detail?.dependencies]);

  const taskNames = useMemo(() => new Map(
    (detail?.tasks || []).map((task) => [task.id, task.specification]),
  ), [detail?.tasks]);

  const project = detail?.project;

  const refreshNow = () => setRefreshTick((value) => value + 1);

  const transition = async (targetStatus: ProjectTargetStatus) => {
    if (!project || action) return;
    setAction(targetStatus);
    setError("");
    setMessage("");
    try {
      const result = await transitionTeamProject(team.id, project.id, targetStatus, project.version);
      setDetail((current) => current ? { ...current, project: result.project } : current);
      setMessage(result.reconciliationQueued
        ? "Project updated. Ready-task reconciliation is queued for durable retry."
        : `Project is now ${result.project.status}.`);
    } catch (reason) {
      if (reason instanceof TeamFlowApiError && reason.code === "team_flow_conflict") {
        setError("Workflow changed in another session. Refreshed the latest version; review it before trying again.");
      } else {
        setError(reason instanceof Error ? reason.message : "Project transition failed");
      }
    } finally {
      setAction("");
      setCancelOpen(false);
      refreshNow();
    }
  };

  const retryDelivery = async (delivery: TeamOutboxDelivery) => {
    if (action) return;
    setAction(`retry:${delivery.eventId}`);
    setError("");
    setMessage("");
    try {
      await retryTeamOutbox(team.id, delivery.eventId, delivery.destination);
      setMessage(`Delivery ${shortID(delivery.eventId)} returned to the pending queue.`);
    } catch (reason) {
      if (reason instanceof TeamFlowApiError && reason.code === "team_outbox_not_retryable") {
        setError("This delivery was already retried or is no longer failed. The list has been refreshed.");
      } else {
        setError(reason instanceof Error ? reason.message : "Delivery retry failed");
      }
    } finally {
      setAction("");
      refreshNow();
    }
  };

  return (
    <section className="flex h-full min-h-0 flex-col bg-background" aria-label="Durable workflow">
      <div className="border-b p-4">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold">Workflow</h2>
            <p className="text-xs text-muted-foreground">Durable Project, DAG, events, and delivery state</p>
          </div>
          <Button variant="ghost" size="icon-sm" onClick={refreshNow} aria-label="Refresh workflow" disabled={Boolean(action)}>
            <RefreshCw className="h-4 w-4" />
          </Button>
        </div>
        {projects.length > 0 && (
          <select
            aria-label="Select Team project"
            className="mt-3 h-9 w-full rounded-md border border-input bg-background px-2 text-sm"
            value={selectedProjectID}
            onChange={(event) => setSelectedProjectID(event.target.value)}
          >
            {projects.map((row) => (
              <option key={row.id} value={row.id}>{row.goal || shortID(row.id)} · {row.status}</option>
            ))}
          </select>
        )}
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto p-4">
        {message && <div className="mb-3 rounded-md border border-emerald-500/30 bg-emerald-500/10 p-2 text-xs text-emerald-700 dark:text-emerald-300" role="status">{message}</div>}
        {error && <div className="mb-3 rounded-md border border-destructive/30 bg-destructive/10 p-2 text-xs text-destructive" role="alert">{error}</div>}

        {loading ? (
          <div className="flex h-40 items-center justify-center" role="status" aria-label="Loading workflows"><Loader2 className="h-5 w-5 animate-spin text-muted-foreground" /></div>
        ) : projects.length === 0 ? (
          <div className="rounded-lg border border-dashed p-6 text-center">
            <GitBranch className="mx-auto h-6 w-6 text-muted-foreground" />
            <p className="mt-2 text-sm font-medium">No durable projects yet</p>
            <p className="mt-1 text-xs text-muted-foreground">Ask the Manager to create and activate a Project for longer-running work.</p>
          </div>
        ) : !project ? (
          <div className="flex h-40 items-center justify-center" role="status"><Loader2 className="h-5 w-5 animate-spin text-muted-foreground" /></div>
        ) : (
          <div className="space-y-4">
            <div className="rounded-lg border bg-card p-3">
              <div className="flex flex-wrap items-center gap-2">
                <StatusBadge status={project.status} />
                <Badge variant="outline">{project.mode}</Badge>
                <span className="ml-auto text-[11px] text-muted-foreground">v{project.version}</span>
              </div>
              <p className="mt-3 text-sm font-medium leading-snug">{project.goal}</p>
              {project.acceptanceCriteria && <p className="mt-2 text-xs text-muted-foreground"><span className="font-medium text-foreground">Acceptance:</span> {project.acceptanceCriteria}</p>}
              {project.iterationTemplate && <p className="mt-1 text-xs text-muted-foreground"><span className="font-medium text-foreground">Iteration:</span> {project.iterationTemplate}</p>}
              <p className="mt-2 flex items-center gap-1 text-[11px] text-muted-foreground"><Clock3 className="h-3 w-3" />Updated {formatTimestamp(project.updatedAt)}</p>
              <div className="mt-3 flex flex-wrap gap-2">
                {project.status === "active" && <Button size="sm" variant="outline" onClick={() => void transition("paused")} disabled={Boolean(action)}><Pause className="mr-1 h-3.5 w-3.5" />Pause</Button>}
                {(project.status === "paused" || project.status === "blocked") && <Button size="sm" onClick={() => void transition("active")} disabled={Boolean(action)}><Play className="mr-1 h-3.5 w-3.5" />Resume</Button>}
                {!terminalProjectStatuses.has(project.status) && (
                  <Button size="sm" variant="destructive" onClick={() => setCancelOpen(true)} disabled={Boolean(action)}><XCircle className="mr-1 h-3.5 w-3.5" />Cancel</Button>
                )}
              </div>
            </div>

            <Tabs defaultValue="tasks">
              <TabsList className="grid w-full grid-cols-3">
                <TabsTrigger value="tasks">Tasks</TabsTrigger>
                <TabsTrigger value="events">Events</TabsTrigger>
                <TabsTrigger value="outbox">Outbox</TabsTrigger>
              </TabsList>

              <TabsContent value="tasks" className="mt-3 space-y-3">
                {project.mode === "LOOP" && detail.iterations.length > 0 && (
                  <div className="space-y-2 rounded-lg border p-3">
                    <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Loop iterations</h3>
                    {detail.iterations.map((iteration) => (
                      <div key={iteration.iteration} className="rounded-md bg-muted/50 p-2 text-xs">
                        <div className="flex items-center gap-2">
                          <span className="font-medium">Iteration {iteration.iteration}/{iteration.maxIterations}</span>
                          {iteration.decision && <StatusBadge status={iteration.decision} />}
                        </div>
                        {iteration.summary && <p className="mt-1 whitespace-pre-wrap text-muted-foreground">{iteration.summary}</p>}
                      </div>
                    ))}
                  </div>
                )}
                {detail.tasks.length === 0 ? (
                  <p className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">No tasks have been persisted.</p>
                ) : detail.tasks.map((task) => {
                  const dependencies = dependenciesByTask.get(task.id) || [];
                  return (
                    <article key={task.id} className="rounded-lg border bg-card p-3">
                      <div className="flex items-start gap-2">
                        {task.status === "accepted" ? <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" /> : task.status === "blocked" || task.status === "interrupted" ? <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" /> : <GitBranch className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />}
                        <div className="min-w-0 flex-1">
                          <p className="text-sm font-medium leading-snug">{task.specification}</p>
                          <p className="mt-1 font-mono text-[10px] text-muted-foreground" title={task.id}>{shortID(task.id)}</p>
                        </div>
                        <StatusBadge status={task.status} />
                      </div>
                      <div className="mt-2 flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                        <span>Assignee: {task.assignedAgentId ? agentNames.get(task.assignedAgentId) || shortID(task.assignedAgentId) : "unassigned"}</span>
                        <span>Attempt {task.attempt}</span>
                        <span>v{task.version}</span>
                      </div>
                      {dependencies.length > 0 && (
                        <div className="mt-2 flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
                          <span>Blocked by</span>
                          {dependencies.map((dependencyID) => <Badge key={dependencyID} variant="outline" className="max-w-full truncate" title={taskNames.get(dependencyID) || dependencyID}>{taskNames.get(dependencyID) || shortID(dependencyID)}</Badge>)}
                        </div>
                      )}
                      {task.revisionFeedback && <div className="mt-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-2 text-xs"><span className="font-medium">Revision:</span> {task.revisionFeedback}</div>}
                      {task.blockedReason && <div className="mt-2 rounded-md border border-destructive/30 bg-destructive/10 p-2 text-xs text-destructive"><span className="font-medium">Blocked:</span> {task.blockedReason}</div>}
                      {task.result && <details className="mt-2 text-xs"><summary className="cursor-pointer font-medium text-muted-foreground">Submitted result</summary><p className="mt-1 whitespace-pre-wrap rounded-md bg-muted/50 p-2">{task.result}</p></details>}
                      <p className="mt-2 text-[10px] text-muted-foreground">Updated {formatTimestamp(task.updatedAt)}</p>
                    </article>
                  );
                })}
              </TabsContent>

              <TabsContent value="events" className="mt-3 space-y-2">
                {events.length === 0 ? (
                  <p className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">No timeline events loaded.</p>
                ) : [...events].reverse().map((event) => (
                  <article key={event.id} className="rounded-lg border p-3">
                    <div className="flex items-center gap-2">
                      <span className="text-xs font-medium">{event.eventType.replaceAll("_", " ")}</span>
                      <Badge variant="outline" className="ml-auto">#{event.sequence}</Badge>
                    </div>
                    <div className="mt-1 flex flex-wrap gap-x-2 text-[10px] text-muted-foreground">
                      <span>{event.actorAgentId ? agentNames.get(event.actorAgentId) || event.actorAgentId : "system"}</span>
                      {event.taskId && <span>Task {shortID(event.taskId)}</span>}
                      <span>{formatTimestamp(event.createdAt)}</span>
                    </div>
                  </article>
                ))}
              </TabsContent>

              <TabsContent value="outbox" className="mt-3 space-y-3">
                <div className="flex gap-1 overflow-x-auto pb-1" aria-label="Delivery status filter">
                  {(["failed", "pending", "processing", "delivered"] as OutboxFilter[]).map((status) => (
                    <Button key={status} size="sm" variant={outboxFilter === status ? "default" : "outline"} onClick={() => setOutboxFilter(status)}>{status}</Button>
                  ))}
                </div>
                {outbox.length === 0 ? (
                  <p className="rounded-lg border border-dashed p-5 text-center text-xs text-muted-foreground">No {outboxFilter} deliveries for this Project.</p>
                ) : outbox.map((delivery) => (
                  <article key={`${delivery.eventId}:${delivery.destination}`} className="rounded-lg border p-3">
                    <div className="flex items-center gap-2">
                      <StatusBadge status={delivery.deliveryStatus} />
                      <span className="min-w-0 flex-1 truncate text-xs font-medium">{delivery.eventType.replaceAll("_", " ")}</span>
                      {delivery.deliveryStatus === "failed" && (
                        <Button size="sm" variant="outline" onClick={() => void retryDelivery(delivery)} disabled={Boolean(action)}>
                          {action === `retry:${delivery.eventId}` ? <Loader2 className="mr-1 h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="mr-1 h-3.5 w-3.5" />}Retry
                        </Button>
                      )}
                    </div>
                    <p className="mt-2 font-mono text-[10px] text-muted-foreground" title={delivery.eventId}>{shortID(delivery.eventId)} · {delivery.destination}</p>
                    <div className="mt-1 flex flex-wrap gap-x-3 text-[10px] text-muted-foreground">
                      <span>Retries {delivery.retryCount}</span>
                      <span>Available {formatTimestamp(delivery.availableAt)}</span>
                      {delivery.lockedUntil && <span>Lease until {formatTimestamp(delivery.lockedUntil)}</span>}
                    </div>
                    {delivery.lastError && <p className="mt-2 whitespace-pre-wrap rounded-md border border-destructive/30 bg-destructive/10 p-2 text-xs text-destructive">{delivery.lastError}</p>}
                  </article>
                ))}
              </TabsContent>
            </Tabs>
          </div>
        )}
      </div>

      <AlertDialog open={cancelOpen} onOpenChange={setCancelOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Cancel this Project?</AlertDialogTitle>
            <AlertDialogDescription>Cancellation is terminal. Active Agent turns may finish, but the workflow will reject further Task transitions.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={Boolean(action)}>Keep Project</AlertDialogCancel>
            <AlertDialogAction variant="destructive" disabled={Boolean(action)} onClick={() => void transition("cancelled")}>{action === "cancelled" ? "Cancelling…" : "Cancel Project"}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  );
}
