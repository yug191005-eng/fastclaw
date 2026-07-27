"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import { Bot, ChevronLeft, Circle, GitBranch, Loader2, Send, Square, User, Users } from "lucide-react";
import { ChatMarkdown } from "@/components/chat-markdown";
import { TeamProjectPanel } from "@/components/team-project-panel";
import { usePageHeader } from "@/components/sidebar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import {
  getTeamRoom,
  sendTeamRoomStream,
  type AgentTeam,
  type ChatHistoryMessage,
  type TeamRoomEvent,
} from "@/lib/api";

interface RoomItem {
  id: string;
  kind: "user" | "manager" | "leader" | "worker" | "status" | "error";
  agentId?: string;
  agentName?: string;
  content: string;
}

function teamIdFromPath(pathname: string): string {
  const match = pathname.match(/^\/teams\/([^/]+)\/room\/?/);
  return match?.[1] && match[1] !== "_" ? decodeURIComponent(match[1]) : "";
}

function parseWorkerId(args?: string): string | undefined {
  if (!args) return undefined;
  try {
    const parsed = JSON.parse(args) as { agentId?: string };
    return parsed.agentId;
  } catch {
    return undefined;
  }
}

function historyItems(history: ChatHistoryMessage[], team: AgentTeam): RoomItem[] {
  const out: RoomItem[] = [];
  const delegatedAgents = new Map<string, string>();
  history.forEach((message, index) => {
    if (message.role === "user" && message.content) {
      out.push({ id: `history-user-${index}`, kind: "user", content: message.content });
      return;
    }
    if (message.role === "assistant") {
      for (const call of message.toolCalls || []) {
        if (call.name === "spawn_subagent") {
          const workerId = parseWorkerId(call.arguments);
          if (workerId) delegatedAgents.set(call.id, workerId);
        }
      }
      if (message.content) {
        out.push({ id: `history-manager-${index}`, kind: "manager", agentId: team.manager.id, agentName: team.manager.name, content: message.content });
      }
      return;
    }
    if (message.role === "tool" && message.content) {
      const delegatedId = message.toolCallId ? delegatedAgents.get(message.toolCallId) : undefined;
      if (!delegatedId) return;
      const isLeader = delegatedId === team.leader.id;
      const worker = team.workers.find((row) => row.id === delegatedId);
      out.push({ id: `history-delegated-${index}`, kind: message.metadata?.error ? "error" : isLeader ? "leader" : "worker", agentId: delegatedId, agentName: isLeader ? team.leader.name : worker?.name || delegatedId, content: message.content });
    }
  });
  return out;
}

export function TeamRoomScreen() {
  const pathname = usePathname();
  const router = useRouter();
  const teamId = teamIdFromPath(pathname);
  const [team, setTeam] = useState<AgentTeam | null>(null);
  const [items, setItems] = useState<RoomItem[]>([]);
  const [message, setMessage] = useState("");
  const [loading, setLoading] = useState(true);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");
  const [announcement, setAnnouncement] = useState("");
  const [workflowOpen, setWorkflowOpen] = useState(false);
  const abortRef = useRef<AbortController | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const endRef = useRef<HTMLDivElement | null>(null);
  const streamManagerId = useRef<string | null>(null);
  const sequence = useRef(0);

  const header = useMemo(() => team ? (
    <div className="flex min-w-0 items-center gap-2">
      <Button variant="ghost" size="icon" className="h-8 w-8" aria-label="Back to Teams" onClick={() => router.push("/teams/")}><ChevronLeft className="h-4 w-4" /></Button>
      <div className="min-w-0"><p className="truncate text-sm font-medium">{team.name}</p><p className="truncate text-xs text-muted-foreground">Team Room · Manager {team.manager.name} · Leader {team.leader.name}</p></div>
    </div>
  ) : null, [router, team]);
  usePageHeader(header, [header]);

  const load = useCallback(async () => {
    if (!teamId) return;
    setLoading(true);
    try {
      const snapshot = await getTeamRoom(teamId);
      setTeam(snapshot.team);
      setItems(historyItems(snapshot.history, snapshot.team));
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load Team Room");
    } finally {
      setLoading(false);
    }
  }, [teamId]);

  useEffect(() => { void load(); return () => abortRef.current?.abort(); }, [load]);
  useEffect(() => { endRef.current?.scrollIntoView({ behavior: running ? "smooth" : "auto" }); }, [items, running]);

  const append = useCallback((item: Omit<RoomItem, "id">) => {
    const id = `live-${Date.now()}-${sequence.current++}`;
    setItems((current) => [...current, { ...item, id }]);
    return id;
  }, []);

  const onEvent = useCallback((event: TeamRoomEvent) => {
    if (!team) return;
    if (event.type === "content_delta") {
      const delta = event.data?.delta || "";
      if (!delta) return;
      setItems((current) => {
        const id = streamManagerId.current;
        if (id) return current.map((item) => item.id === id ? { ...item, content: item.content + delta } : item);
        const newId = `manager-stream-${Date.now()}-${sequence.current++}`;
        streamManagerId.current = newId;
        return [...current, { id: newId, kind: "manager", agentId: team.manager.id, agentName: team.manager.name, content: delta }];
      });
      return;
    }
    if (event.type === "content") {
      const content = event.data?.content || "";
      if (!content) return;
      setItems((current) => {
        const id = streamManagerId.current;
        streamManagerId.current = null;
        if (id) return current.map((item) => item.id === id ? { ...item, content } : item);
        return [...current, { id: `manager-final-${Date.now()}-${sequence.current++}`, kind: "manager", agentId: team.manager.id, agentName: team.manager.name, content }];
      });
      return;
    }
    if (event.type === "team_leader_started") {
      const status = `${team.leader.name} started coordinating: ${event.data?.task || "team objective"}`;
      setAnnouncement(status);
      append({ kind: "status", agentId: team.leader.id, agentName: team.leader.name, content: status });
      return;
    }
    if (event.type === "team_leader_completed") {
      setAnnouncement(`${team.leader.name} completed team coordination.`);
      append({ kind: "leader", agentId: team.leader.id, agentName: team.leader.name, content: event.data?.content || "Team coordination completed" });
      return;
    }
    if (event.type === "team_leader_failed") {
      const failure = event.data?.message || "Team Leader failed";
      setAnnouncement(`${team.leader.name} failed: ${failure}`);
      append({ kind: "error", agentId: team.leader.id, agentName: team.leader.name, content: failure });
      return;
    }
    if (event.type === "team_worker_started") {
      const workerId = event.data?.agentId || "";
      const worker = team.workers.find((row) => row.id === workerId);
      const status = `${worker?.name || workerId} started: ${event.data?.task || "delegated task"}`;
      setAnnouncement(status);
      append({ kind: "status", agentId: workerId, agentName: worker?.name || workerId, content: status });
      return;
    }
    if (event.type === "team_worker_completed") {
      const workerId = event.data?.agentId || "";
      const worker = team.workers.find((row) => row.id === workerId);
      setAnnouncement(`${worker?.name || workerId} completed the delegated task.`);
      append({ kind: "worker", agentId: workerId, agentName: worker?.name || workerId, content: event.data?.content || "Task completed" });
      return;
    }
    if (event.type === "team_worker_failed") {
      const workerId = event.data?.agentId || "";
      const worker = team.workers.find((row) => row.id === workerId);
      const failure = event.data?.message || "Worker failed";
      setAnnouncement(`${worker?.name || workerId} failed: ${failure}`);
      append({ kind: "error", agentId: workerId, agentName: worker?.name || workerId, content: failure });
      return;
    }
    if (event.type === "error") {
      const detail = event.data?.message || "Team run failed";
      setAnnouncement(detail);
      append({ kind: "error", content: detail });
    }
  }, [append, team]);

  const send = async () => {
    const text = message.trim();
    if (!text || !team || running) return;
    setMessage("");
    setError("");
    setAnnouncement("Team run started.");
    setRunning(true);
    streamManagerId.current = null;
    append({ kind: "user", content: text });
    const controller = new AbortController();
    abortRef.current = controller;
    let completed = false;
    try {
      await sendTeamRoomStream(team.id, text, onEvent, controller.signal);
      completed = true;
    } catch (err) {
      if (!controller.signal.aborted) {
        const detail = err instanceof Error ? err.message : "Team run failed";
        setError(detail);
        append({ kind: "error", content: detail });
      }
    } finally {
      const cancelled = controller.signal.aborted;
      if (abortRef.current === controller) abortRef.current = null;
      setRunning(false);
      streamManagerId.current = null;
      setAnnouncement(cancelled ? "Team run cancelled." : completed ? "Team run completed." : "Team run failed.");
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  };

  const stop = () => {
    const controller = abortRef.current;
    if (!controller || controller.signal.aborted) return;
    append({ kind: "status", content: "Team run cancelled by user." });
    setAnnouncement("Cancelling Team run.");
    controller.abort();
  };

  if (loading) return <div className="flex h-[calc(100svh-3rem)] items-center justify-center" role="status" aria-label="Loading Team Room"><Loader2 className="h-7 w-7 animate-spin text-muted-foreground" /></div>;
  if (!team) return <div className="mx-auto max-w-xl p-8 text-center"><p className="text-destructive" role="alert">{error || "Team not found"}</p><Button className="mt-4" variant="outline" onClick={() => router.push("/teams/")}>Back to Teams</Button></div>;

  return (
    <div className="flex h-[calc(100svh-3rem)] min-h-0 flex-col">
      <div className="sr-only" role="status" aria-live="polite" aria-atomic="true">{announcement}</div>
      <div className="border-b px-4 py-3">
        <div className="mx-auto flex max-w-5xl flex-wrap items-center gap-2">
          <Badge className="gap-1"><Bot className="h-3 w-3" />Manager · {team.manager.name}</Badge>
          <Badge variant="secondary" className="gap-1"><Bot className="h-3 w-3" />Team Leader · {team.leader.name}</Badge>
          {team.workers.map((worker) => <Badge key={worker.id} variant="secondary" className="gap-1"><Users className="h-3 w-3" />{worker.name}</Badge>)}
          <Button size="sm" variant="outline" className="ml-auto xl:hidden" onClick={() => setWorkflowOpen(true)}><GitBranch className="mr-1 h-3.5 w-3.5" />Workflow</Button>
          <span className="ml-auto hidden text-xs text-muted-foreground xl:inline">AgentTeams delegation boundary enforced</span>
        </div>
      </div>

      <div className="flex min-h-0 flex-1">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5">
            <div className="mx-auto max-w-4xl space-y-4">
              {items.length === 0 && <div className="rounded-xl border border-dashed p-10 text-center"><NetworkIntro team={team} /></div>}
              {items.map((item) => <RoomBubble key={item.id} item={item} />)}
              <div>
                {running && <div className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Team is collaborating…</div>}
              </div>
              <div ref={endRef} />
            </div>
          </div>

          <div className="border-t bg-background/95 p-4 backdrop-blur">
            <div className="mx-auto max-w-4xl">
              {error && <p className="mb-2 text-xs text-destructive" role="alert">{error}</p>}
              <div className="flex items-end gap-2 rounded-xl border bg-card p-2 shadow-sm">
                <Textarea ref={inputRef} aria-label="Message Team Manager" value={message} onChange={(event) => setMessage(event.target.value)} onKeyDown={(event) => { if (event.nativeEvent.isComposing) return; if (event.key === "Enter" && !event.shiftKey) { event.preventDefault(); void send(); } }} placeholder={`Send an outcome to Manager ${team.manager.name}…`} className="max-h-40 min-h-11 resize-none border-0 bg-transparent shadow-none focus-visible:ring-0" disabled={running} />
                {running ? <Button size="icon" variant="outline" aria-label="Stop team run" onClick={stop}><Square className="h-4 w-4" /></Button> : <Button size="icon" aria-label="Send to Manager" disabled={!message.trim()} onClick={() => void send()}><Send className="h-4 w-4" /></Button>}
              </div>
              <p className="mt-2 text-center text-xs text-muted-foreground">The global Manager delegates to this Team Leader; the Leader delegates only to this Team&apos;s Workers.</p>
            </div>
          </div>
        </div>

        <aside className="hidden w-[400px] shrink-0 border-l xl:block">
          <TeamProjectPanel team={team} />
        </aside>
      </div>

      <Sheet open={workflowOpen} onOpenChange={setWorkflowOpen}>
        <SheetContent side="right" className="w-[92vw] gap-0 p-0 sm:max-w-md">
          <SheetHeader className="sr-only">
            <SheetTitle>Team workflow</SheetTitle>
            <SheetDescription>Durable Project, Task, event, and delivery state.</SheetDescription>
          </SheetHeader>
          <TeamProjectPanel team={team} />
        </SheetContent>
      </Sheet>
    </div>
  );
}

function NetworkIntro({ team }: { team: AgentTeam }) {
  return <><div className="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-primary/10"><Users className="h-5 w-5 text-primary" /></div><h2 className="font-medium">{team.name} is ready</h2><p className="mt-1 text-sm text-muted-foreground">Describe an outcome. {team.manager.name} will brief {team.leader.name}; the Leader will coordinate Workers and return a reviewed result for the Manager&apos;s final answer.</p></>;
}

function RoomBubble({ item }: { item: RoomItem }) {
  if (item.kind === "status") return <div className="flex items-center gap-2 rounded-lg border bg-muted/30 px-3 py-2 text-xs text-muted-foreground"><Circle className="h-2.5 w-2.5 fill-amber-400 text-amber-400" /><span>{item.content}</span></div>;
  const isUser = item.kind === "user";
  const isError = item.kind === "error";
  return <div className={`flex gap-3 ${isUser ? "justify-end" : "justify-start"}`} role={isError ? "alert" : undefined}>
    {!isUser && <div className={`mt-1 flex h-8 w-8 shrink-0 items-center justify-center rounded-full ${item.kind === "worker" ? "bg-cyan-500/15 text-cyan-600" : isError ? "bg-destructive/15 text-destructive" : "bg-primary/15 text-primary"}`}>{item.kind === "worker" ? <Users className="h-4 w-4" /> : <Bot className="h-4 w-4" />}</div>}
    <div className={`max-w-[85%] rounded-2xl px-4 py-3 ${isUser ? "bg-primary text-primary-foreground" : isError ? "border border-destructive/30 bg-destructive/10" : "border bg-card"}`}>
      {!isUser && item.agentName && <div className="mb-1 flex items-center gap-2 text-xs font-medium"><span>{item.agentName}</span><Badge variant="outline" className="h-5 px-1.5 text-[10px]">{item.kind === "worker" ? "Worker" : item.kind === "leader" ? "Team Leader" : "Manager"}</Badge></div>}
      {isUser ? <p className="whitespace-pre-wrap text-sm">{item.content}</p> : <ChatMarkdown text={item.content} />}
    </div>
    {isUser && <div className="mt-1 flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-muted"><User className="h-4 w-4" /></div>}
  </div>;
}
