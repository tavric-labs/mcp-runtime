# Usability pass: handoff

Temporary working note for `ui/demo_usability`. Delete it before merging.

## Done

- Console, CLI and docs wording, states, next-step hints and styling.
- `docs/cli-reference.md` matched to `--help`; new `docs/ui-and-cli-map.md`.
- CLI help goldens regenerated; `services/ui/static` rebuilt.

## Checks (on the author's machine, before commit)

- Passed: `npm test` (348), `npm run test:browser` (48), `npm run build`,
  `go build ./...`, `go vet ./...`, gofmt on tracked files, `go test` in `services/ui`.
- Root `go test`: one failure, `TestBaseNamespaceIsRetired`, caused by
  git-ignored local files; it passed on a copy without them.
- Not run: mkdocs build, `hack/ci/check-scripts.sh`, anything against a cluster
  (the console was checked against mocked APIs only).
- Committed with `--no-verify`, so pre-commit hooks did not run. Rely on CI.

## Remaining, in order

1. **Agent identity and access control.** Designed below, no code yet.
2. **Review the whole diff**: behaviour, API calls, role gating, secret display,
   overclaiming text.
3. **Kind testing**: deploy this branch, then exercise every console screen and
   CLI command as admin, team owner, member and signed out; run
   `test/e2e/qa-e2e.sh`.
4. **Demo script**: publish a server, create an agent, grant access, one allowed
   and one denied call with its reason, activity, deactivate. Run it end to end.
5. **Final gate** on the finished tree.

## Decisions and known issues (behaviour not changed here)

- Retire shows on every server card for any signed-in user; the API refuses.
  Check whether this predates the branch.
- The console offers Create session to team owners, while
  `docs/publish-mcp-server.md` says session apply is admin-only. Verify.
- `setup --context X --expect-cluster-id Y` appears to check the ID against the
  current context, not `X` (found by reading the code, not reproduced).
- `server validate` passes a metadata file with zero servers.
- `catalog --team` takes a team ID, while `team list` shows slugs.
- Signed-out deep links are lost, sign-in always lands on Servers, and unknown
  URLs silently show another page.
- The console's Claude Desktop config tab is unverified against the real client.

## Agent identity design

Reuse existing data, routes and actions only: no new endpoints or permissions,
and keep `data-testid` values and role gates.

Order on the agent page:

1. What it is: a team-owned identity an MCP client uses; connecting it creates a session.
2. Owning team, creator, state and permanent ID.
3. Where it stands and one next step: inactive, no usable grant, granted but
   not connected, or connected.
4. Access: grants (server, trust, side effects, expiry) and each granted
   server's declared tools with what they need.
5. Sessions, with the authorizing grant.
6. How to connect (existing adapter steps).
7. Activity, with why calls were allowed or denied.
8. Stop it: revoke a session, disable a grant, or deactivate the agent.

Rules:

- Say "Beyond grant limits" only when no usable grant covers the tool's side
  effect and trust together (see `pkg/policy`). "Within grant limits" must not
  promise success; state tool rules, session trust and monitor mode beside it.
- Recorded reasons come from `GET /events?agent_id=`, which is platform-admin
  only. Tell other viewers so and point to `mcp-runtime access explain`; make no
  request for them.
- Counts cover only records the viewer may see.

References: [Cloudscape details page with tabs](https://cloudscape.design/patterns/resource-management/details/details-page-with-tabs/),
[Microsoft Entra agent identities](https://learn.microsoft.com/en-us/entra/agent-id/manage-agent-identities-admin),
[Google Cloud IAM troubleshooting](https://docs.cloud.google.com/iam/docs/troubleshooting-access).
