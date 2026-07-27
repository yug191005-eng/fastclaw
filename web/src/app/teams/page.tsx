"use client";

import { useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import { Bot, Network, Plus, Trash2, Users } from "lucide-react";
import {
  createTeam,
  deleteTeam,
  getAgents,
  listTeams,
  TeamFlowApiError,
  type AgentDetail,
  type AgentTeam,
} from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { Badge } from "@/components/ui/badge";

const maxWorkers = 8;

export default function TeamsPage() {
  const router = useRouter();
  const [teams, setTeams] = useState<AgentTeam[]>([]);
  const [agents, setAgents] = useState<AgentDetail[]>([]);
  const [loading, setLoading] = useState(true);
  const [dialogOpen, setDialogOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [managerId, setManagerId] = useState("");
  const [leaderId, setLeaderId] = useState("");
  const [workerIds, setWorkerIds] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [blockedProject, setBlockedProject] = useState<{ teamId: string; projectId: string } | null>(null);

  const refresh = async () => {
    setLoading(true);
    try {
      const [teamRows, agentRows] = await Promise.all([listTeams(), getAgents()]);
      setTeams(teamRows);
      setAgents(agentRows.filter((agent) => agent.role !== "viewer" && !agent.id.startsWith("agt_creator_")));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load teams");
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => { void refresh(); }, []);

  const globalManagerId = teams[0]?.managerAgentId || "";
  const occupiedAgentIds = useMemo(() => new Set(
    teams.flatMap((team) => [team.leaderAgentId, ...team.workerAgentIds]),
  ), [teams]);
  const availableAgents = useMemo(
    () => agents.filter((agent) => !occupiedAgentIds.has(agent.id) || agent.id === leaderId || workerIds.includes(agent.id)),
    [agents, occupiedAgentIds, leaderId, workerIds],
  );
  const eligibleWorkers = useMemo(
    () => availableAgents.filter((agent) => agent.id !== managerId && agent.id !== leaderId),
    [availableAgents, managerId, leaderId],
  );

  const openCreate = () => {
    const first = globalManagerId || agents.find((agent) => !occupiedAgentIds.has(agent.id))?.id || "";
    const second = agents.find((agent) => agent.id !== first && !occupiedAgentIds.has(agent.id))?.id || "";
    setName("");
    setDescription("");
    setManagerId(first);
    setLeaderId(second);
    setWorkerIds([]);
    setError("");
    setBlockedProject(null);
    setDialogOpen(true);
  };

  const submit = async () => {
    if (!name.trim() || !managerId || !leaderId || managerId === leaderId || workerIds.length === 0 || workerIds.length > maxWorkers) return;
    setSaving(true);
    setError("");
    try {
      const team = await createTeam({
        name: name.trim(),
        description: description.trim() || undefined,
        managerAgentId: managerId,
        leaderAgentId: leaderId,
        workerAgentIds: workerIds,
      });
      setDialogOpen(false);
      router.push(`/teams/${team.id}/room/`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create team");
    } finally {
      setSaving(false);
    }
  };

  const remove = async (team: AgentTeam) => {
    if (!window.confirm(`Delete team “${team.name}”? Agent configurations and chats are kept.`)) return;
    setBlockedProject(null);
    try {
      await deleteTeam(team.id);
      setTeams((current) => current.filter((row) => row.id !== team.id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete team");
      if (err instanceof TeamFlowApiError && err.code === "team_flow_active" && err.projectId) {
        setBlockedProject({ teamId: team.id, projectId: err.projectId });
      }
    }
  };

  return (
    <div className="mx-auto max-w-6xl space-y-6 p-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Agent Teams</h1>
          <p className="mt-1 text-sm text-muted-foreground">
            One global Manager coordinates multiple Teams; every Team has one Leader and exclusive Workers.
          </p>
        </div>
        <Button onClick={openCreate} disabled={agents.length < 3}>
          <Plus className="mr-2 h-4 w-4" /> Create team
        </Button>
      </div>

      {error && <div className="flex flex-wrap items-center gap-3 rounded-lg border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive" role="alert"><span className="min-w-0 flex-1">{error}</span>{blockedProject && <Button size="sm" variant="outline" onClick={() => router.push(`/teams/${blockedProject.teamId}/room/?project=${encodeURIComponent(blockedProject.projectId)}`)}>Open active Project</Button>}</div>}

      {loading ? (
        <div className="flex h-48 items-center justify-center" role="status" aria-label="Loading Agent Teams">
          <div className="h-8 w-8 animate-spin rounded-full border-2 border-muted border-t-primary" />
        </div>
      ) : teams.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex min-h-64 flex-col items-center justify-center text-center">
            <div className="mb-4 rounded-full bg-primary/10 p-4"><Network className="h-8 w-8 text-primary" /></div>
            <h2 className="text-lg font-medium">Build your first Agent Team</h2>
            <p className="mt-2 max-w-lg text-sm text-muted-foreground">
              The global Manager owns the user outcome. Each Team Leader plans and reviews its Team&apos;s work, while Workers execute specialized tasks.
            </p>
            {agents.length < 3 ? (
              <Button className="mt-5" variant="outline" onClick={() => router.push("/agents/")}>
                Create at least three Agents
              </Button>
            ) : (
              <Button className="mt-5" onClick={openCreate}><Plus className="mr-2 h-4 w-4" />Create team</Button>
            )}
          </CardContent>
        </Card>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {teams.map((team) => (
            <Card key={team.id} className="flex flex-col">
              <CardHeader>
                <div className="flex items-start justify-between gap-3">
                  <div>
                    <CardTitle>{team.name}</CardTitle>
                    <CardDescription className="mt-1 line-clamp-2">{team.description || "Manager → Team Leader → Workers"}</CardDescription>
                  </div>
                  <Badge variant="secondary">{team.workers.length} Workers</Badge>
                </div>
              </CardHeader>
              <CardContent className="flex flex-1 flex-col gap-4">
                <div className="space-y-2 text-sm">
                  <div className="flex items-center gap-2"><Bot className="h-4 w-4 text-primary" /><span className="text-muted-foreground">Manager</span><span className="font-medium">{team.manager.name}</span></div>
                  <div className="flex items-center gap-2"><Bot className="h-4 w-4 text-primary" /><span className="text-muted-foreground">Team Leader</span><span className="font-medium">{team.leader.name}</span></div>
                  <div className="flex items-start gap-2"><Users className="mt-0.5 h-4 w-4 text-muted-foreground" /><span className="text-muted-foreground">Workers</span><span>{team.workers.map((worker) => worker.name).join(", ")}</span></div>
                </div>
                <div className="mt-auto flex gap-2">
                  <Button className="flex-1" onClick={() => router.push(`/teams/${team.id}/room/`)}>Open room</Button>
                  <Button variant="outline" size="icon" aria-label={`Delete ${team.name}`} onClick={() => void remove(team)}><Trash2 className="h-4 w-4" /></Button>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Create Agent Team</DialogTitle>
            <DialogDescription>Every Team has one Leader and exclusive Workers. All Teams share the same global Manager.</DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-2">
            <div className="space-y-2"><Label htmlFor="team-name">Name</Label><Input id="team-name" value={name} onChange={(event) => setName(event.target.value)} placeholder="Product delivery" maxLength={80} /></div>
            <div className="space-y-2"><Label htmlFor="team-description">Description</Label><Textarea id="team-description" value={description} onChange={(event) => setDescription(event.target.value)} placeholder="What this team is responsible for" /></div>
            <div className="space-y-2">
              <Label htmlFor="team-manager">Manager</Label>
              <select id="team-manager" disabled={Boolean(globalManagerId)} className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm disabled:opacity-70" value={managerId} onChange={(event) => {
                const id = event.target.value;
                setManagerId(id);
                if (id === leaderId) setLeaderId("");
                setWorkerIds((ids) => ids.filter((workerId) => workerId !== id));
              }}>
                <option value="">Select Manager</option>
                {agents.map((agent) => <option key={agent.id} value={agent.id}>{agent.name}</option>)}
              </select>
              {globalManagerId && <p className="text-xs text-muted-foreground">The global Manager is fixed after the first Team is created.</p>}
            </div>
            <div className="space-y-2">
              <Label htmlFor="team-leader">Team Leader</Label>
              <select id="team-leader" className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm" value={leaderId} onChange={(event) => { setLeaderId(event.target.value); setWorkerIds((ids) => ids.filter((id) => id !== event.target.value)); }}>
                <option value="">Select Team Leader</option>
                {availableAgents.filter((agent) => agent.id !== managerId).map((agent) => <option key={agent.id} value={agent.id}>{agent.name}</option>)}
              </select>
            </div>
            <fieldset className="space-y-2">
              <legend className="text-sm font-medium">Workers <span className="font-normal text-muted-foreground">({workerIds.length}/{maxWorkers})</span></legend>
              <div className="max-h-44 space-y-1 overflow-y-auto rounded-md border p-2">
                {eligibleWorkers.map((agent) => {
                  const checked = workerIds.includes(agent.id);
                  const disabled = !checked && workerIds.length >= maxWorkers;
                  return <label key={agent.id} className={`flex items-center gap-3 rounded px-2 py-2 ${disabled ? "cursor-not-allowed opacity-50" : "cursor-pointer hover:bg-muted"}`}><input type="checkbox" checked={checked} disabled={disabled} onChange={() => setWorkerIds((ids) => checked ? ids.filter((id) => id !== agent.id) : ids.length < maxWorkers ? [...ids, agent.id] : ids)} /><span className="text-sm">{agent.name}</span></label>;
                })}
              </div>
              <p className="text-xs text-muted-foreground">Select 1–8 Workers. Team members cannot belong to another Team.</p>
            </fieldset>
          </div>
          {error && <p className="text-sm text-destructive" role="alert">{error}</p>}
          <DialogFooter><Button variant="outline" onClick={() => setDialogOpen(false)}>Cancel</Button><Button onClick={() => void submit()} disabled={saving || !name.trim() || !managerId || !leaderId || managerId === leaderId || workerIds.length === 0 || workerIds.length > maxWorkers}>{saving ? "Creating…" : "Create and open room"}</Button></DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
