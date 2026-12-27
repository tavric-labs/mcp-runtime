import { StatusBadge } from "../../ui/Badge";
import { CopyButton } from "../../ui/CopyButton";
import { EmptyState } from "../../ui/States";
import type { TeamMembership } from "../../api/types";

type TeamMembershipPanelProps = {
  teams: TeamMembership[];
};

function roleTone(role: string): "info" | "neutral" {
  return role.toLowerCase() === "owner" ? "info" : "neutral";
}

export function TeamMembershipPanel({ teams }: TeamMembershipPanelProps) {
  return (
    <section className="section">
      <div className="section-head">
        <h2 className="section-title" id="team-membership-title">
          Team membership
        </h2>
        <p className="section-note">A team’s servers live in its namespace.</p>
      </div>

      {teams.length === 0 ? (
        <EmptyState
          icon="users"
          title="You are not a member of any team."
          detail="Ask a team owner or administrator to add you."
          testId="teams-empty"
        />
      ) : (
        <>
          <p className="section-note" data-testid="team-id-help">
            The team slug names a team in CLI commands, for example <code translate="no">mcp-runtime agent list &lt;team-slug&gt;</code>. The team ID identifies it in access grants.
          </p>
          <ul className="server-grid" data-testid="team-list">
            {teams.map((team) => {
              const namespace = team.namespace || team.team_namespace || "";
              const slug = team.slug || team.team_slug || "";
              const teamID = team.id || team.team_id || "";
              const name = team.name || team.team_name || slug || "Team";
              const owner = team.role?.toLowerCase() === "owner";
              return (
                <li key={teamID || slug || namespace} data-testid="team-item">
                  <article className="server-card team-membership-card">
                    <div className="server-card-head">
                      <div>
                        <h3 className="server-card-name">{name}</h3>
                        <p className="server-card-namespace">{namespace ? `Namespace ${namespace}` : "No namespace"}</p>
                      </div>
                      {team.role ? (
                        <StatusBadge tone={roleTone(team.role)}>
                          {`Your role: ${team.role}`}
                        </StatusBadge>
                      ) : null}
                    </div>
                    {slug || teamID ? (
                      <dl className="team-membership-ids">
                        {slug ? (
                          <div>
                            <dt>Team slug</dt>
                            <dd className="copy-row">
                              <span className="copy-value" translate="no" title={slug}>
                                {slug}
                              </span>
                              <CopyButton value={slug} label={`Copy the slug for ${team.name || team.team_name || slug}`} />
                            </dd>
                          </div>
                        ) : null}
                        {teamID ? (
                          <div>
                            <dt>Team ID</dt>
                            <dd className="copy-row">
                              <span className="copy-value" translate="no" title={teamID}>
                                {teamID}
                              </span>
                              <CopyButton value={teamID} label={`Copy the team ID for ${name}`} />
                            </dd>
                          </div>
                        ) : null}
                      </dl>
                    ) : null}
                    {slug ? (
                      <p className="team-membership-links">
                        <a className="link-button" href={`#/agents?team=${encodeURIComponent(slug)}`} aria-label={`View agents of ${name}`}>View agents</a>
                        {owner ? (
                          <a className="link-button" href={`#/workspace/team?team=${encodeURIComponent(slug)}`} aria-label={`Manage members of ${name}`}>Manage members</a>
                        ) : (
                          <span className="team-membership-muted">Team owners manage members.</span>
                        )}
                      </p>
                    ) : null}
                  </article>
                </li>
              );
            })}
          </ul>
        </>
      )}
    </section>
  );
}
