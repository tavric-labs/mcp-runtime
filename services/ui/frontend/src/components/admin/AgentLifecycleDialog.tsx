import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { getAgent, setAgentActive } from "../../api/admin";
import type { AgentRecord, SessionSummary } from "../../api/types";
import { ADMIN_QUERY_KEY } from "../../hooks/useAdminData";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { Button } from "../../ui/Button";
import { ErrorState, LoadingState } from "../../ui/States";
import { AccessLink, revocationLabel } from "../access/accessLinks";
import { sessionState } from "./AccessControlPanel";
import { readableError } from "../../lib/format";

export function AgentLifecycleDialog({ agent, onClose, onChanged }: { agent: AgentRecord; onClose: () => void; onChanged: () => void }) {
  const snapshot = useQuery({ queryKey: [ADMIN_QUERY_KEY, "agent-lifecycle", agent.id], queryFn: () => getAgent(agent.id), staleTime: 0, retry: false });
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ sessions: SessionSummary[]; before: SessionSummary[]; error: string; verified: boolean; status?: string } | null>(null);
  const [deactivating] = useState(agent.status === "active");
  const sessions = snapshot.data?.sessions ?? [];
  async function apply() {
    if (!snapshot.data?.can_manage || busy) return;
    const before = result?.verified ? result.sessions : snapshot.data.sessions;
    setBusy(true);
    let error = "";
    try { await setAgentActive(agent.id, !deactivating); }
    catch (cause) { error = readableError(cause, "Agent update failed. Try again."); }
    // A failed response can follow a committed change: re-read final state.
    try {
      const after = await getAgent(agent.id);
      setResult({ sessions: after.sessions, before, error, verified: true, status: after.agent.status });
    } catch {
      setResult({ sessions: [], before, error: `${error ? `${error} ` : ""}Final agent and session states could not be verified. Refresh before retrying.`, verified: false });
    }
    onChanged();
    setBusy(false);
  }
  if (result) {
    const changed = result.sessions.filter((session) => session.revoked && session.revocation_cause === "agent_deactivated" && result.before.some((prior) => prior.namespace === session.namespace && prior.name === session.name && !prior.revoked));
    const settled = result.verified && !result.error;
    const resultTitle = settled && deactivating && result.status === "inactive" ? "Agent deactivated"
      : settled && !deactivating && result.status === "active" ? "Agent reactivated"
      : `${deactivating ? "Deactivation" : "Reactivation"} could not be confirmed`;
    return <ConfirmDialog title={resultTitle} body={<>
      {result.error ? <><p className="notice notice-danger" role="alert">{result.error}</p>{deactivating ? <Button variant="secondary" disabled={busy} onClick={() => void apply()}>Retry deactivation</Button> : null}</> : null}
      {result.verified ? <><p>Final agent status: {result.status === "active" ? "Active" : result.status === "inactive" ? "Inactive" : result.status}. {deactivating ? `${changed.length} visible ${changed.length === 1 ? "session" : "sessions"} newly recorded as revoked by agent deactivation.` : "Previously revoked sessions remain revoked."} {result.status === "active" ? "Next: start the adapter again from the Connect tab." : result.status === "inactive" ? "Reactivate this agent to allow new sessions." : ""}</p>
        <p>Results cover sessions visible to you. Concurrent changes may also appear.</p>
        <ul>{result.sessions.map((session) => <li key={`${session.namespace}/${session.name}`}><AccessLink kind="session" namespace={session.namespace} name={session.name} agent={agent.id} />: {sessionState(session).label}{session.revoked ? ` — ${revocationLabel(session)}` : ""}</li>)}</ul>
      </> : null}
    </>} confirmLabel="Done" busy={busy} onConfirm={onClose} onCancel={onClose} testId="agent-lifecycle-result" />;
  }
  const active = sessions.filter((session) => sessionState(session).label === "Active");
  const revocable = sessions.filter((session) => !session.revoked);
  return <ConfirmDialog title={`${deactivating ? "Deactivate" : "Reactivate"} agent “${agent.name}”?`} body={<>
    {snapshot.isPending ? <LoadingState label="Loading visible session impact…" /> : snapshot.error ? <ErrorState title="Session impact could not be loaded." detail={`${readableError(snapshot.error, "Could not load the visible sessions.")} ${deactivating ? "Deactivation" : "Reactivation"} is unavailable until this loads.`} onRetry={() => void snapshot.refetch()} /> : <>
      <p>{deactivating ? "Deactivating revokes every session for this agent right away, including sessions outside this view. Clients using it are disconnected and its tool calls are denied." : "Reactivating lets this agent connect again with the same agent ID and its existing grants. Previously revoked sessions stay revoked, so each client must reconnect to get a new session."}</p>
      {deactivating ? <p>{`${active.length} visible active ${active.length === 1 ? "session" : "sessions"} will lose access.`}</p> : null}
      {deactivating && revocable.length ? <><p>Sessions that will be revoked:</p><ul>{revocable.map((session) => <li key={`${session.namespace}/${session.name}`}>{session.namespace}/{session.name} — {sessionState(session).label}</li>)}</ul></> : null}
      <p>{deactivating ? "You can reactivate it later: the agent ID, its grants and its session history are kept. Reactivating does not restore sessions; revoked sessions stay revoked, so clients must reconnect." : "The agent ID and session history are kept."}</p>
    </>}
  </>} confirmLabel={deactivating ? "Deactivate agent" : "Reactivate agent"} destructive={deactivating} busy={busy} confirmDisabled={!snapshot.data?.can_manage || snapshot.isFetching || Boolean(snapshot.error)} onConfirm={apply} onCancel={onClose} testId="agent-confirm" confirmTestId="agent-confirm-yes" cancelTestId="agent-confirm-cancel" />;
}
