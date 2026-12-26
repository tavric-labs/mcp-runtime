import Foundation

@main
enum ProfileDraftTests {
    static func main() {
        var draft = ProfileDraft(server: " cully ", agent: " agt_test ", namespace: " team-a ", runtimeURL: "https://mcp.example.com", exactEndpoint: false)
        expect(draft.validationMessage == nil, "valid required fields")
        expect(draft.serverName == "cully" && draft.agentID == "agt_test" && draft.namespaceName == "team-a", "trim form input")
        expect(draft.endpoint == "https://mcp.example.com/cully/mcp", "default endpoint")

        draft.runtimeURL = "https://example.com/prefix/?tenant=dev%2Fqa"
        expect(draft.endpoint == "https://example.com/prefix/cully/mcp?tenant=dev%2Fqa", "base URL query stays after appended path")
        draft.exactEndpoint = true
        expect(draft.endpoint == draft.runtimeURL, "exact endpoint preserves custom path and encoded query")

        for invalid in ["ftp://example.com/mcp", "https:///mcp", "https://user:secret@example.com/mcp", "https://example.com/mcp#fragment", ""] {
            draft.runtimeURL = invalid
            expect(draft.validationMessage != nil, "reject invalid MCP endpoint")
        }
        draft.runtimeURL = "http://localhost:8088/custom/mcp"
        expect(draft.validationMessage == nil, "local HTTP endpoint")
        draft.agent = " "
        expect(draft.validationMessage?.contains("Agent ID") == true, "require agent before enrollment")
        draft.agent = "agt_test"
        draft.server = "mcp"
        expect(draft.validationMessage != nil, "reject reserved local path")
        draft.server = "other/mcp"
        expect(draft.validationMessage != nil, "reject endpoint in server name")
        draft.server = "Cully Server"
        expect(draft.localSlug == "cully-server", "preview matches daemon slug")

        // Editing a profile reuses the Add sheet's Agent ID rule.
        expect(ProfileDraft.agentValidationMessage(" agt_new ") == nil, "edit accepts a trimmed agent ID")
        expect(ProfileDraft.agentValidationMessage("  ")?.contains("Agent ID") == true, "edit rejects a blank agent ID")
        expect(ProfileDraft.agentValidationMessage("") == ProfileDraft(server: "x", agent: "", namespace: "", runtimeURL: "https://h", exactEndpoint: false).validationMessage, "edit and add share one message")
        expect(ProfileDraft.trimmedAgentID(" agt_new \n") == "agt_new", "edit sends the trimmed agent ID")

        expect(AdapterTimestamp.date("2026-10-21T06:24:26.359055Z") != nil, "display fractional daemon timestamps")
        expect(AdapterTimestamp.date("2026-10-21T06:24:26Z") != nil, "display whole-second timestamps")
        expect(AdapterTimestamp.date("unavailable") == nil, "invalid timestamp fallback")
        // The CLI requires --api-url, so a copied sign-in command must carry it.
        expect(AdapterCommands.signIn().contains("--api-url https://"), "copied sign-in command includes the platform URL")
        expect(AdapterCommands.signIn(platformURL: " http://localhost:18080 ").hasSuffix("--api-url http://localhost:18080"), "custom platform URL is trimmed")
        expect(AdapterCommands.signIn(platformURL: "").contains("https://platform.mcpruntime.org"), "blank URL falls back to the hosted platform")

        // A profile that only needs a sign-in must not also claim the platform
        // host is down, and must not repeat the sign-in instruction as a raw error.
        expect(ProfileCopy.upstreamLine(upstreamReachable: false, authState: "sign_in_required") == nil, "no outage claim when sign-in is the cause")
        expect(ProfileCopy.upstreamLine(upstreamReachable: false, authState: "renewal_failed") == "Platform host did not answer the last check", "outage still reported for other states")
        expect(ProfileCopy.upstreamLine(upstreamReachable: true, authState: "enrolled") == "Platform host answered the last check", "reachable wording kept")
        expect(ProfileCopy.upstreamLine(upstreamReachable: nil, authState: "not_enrolled") == "Platform host has not been checked yet", "unchecked wording kept")
        expect(ProfileCopy.problemLine(authState: "sign_in_required", problem: "sign-in required; run mcp-runtime auth login --api-url <platform-url>") == nil, "sign-in instruction is not repeated as an error")
        expect(ProfileCopy.problemLine(authState: "sign_in_required", problem: "agent not found") == "agent not found", "other problems still shown")
        expect(ProfileCopy.problemLine(authState: "renewal_failed", problem: "sign-in required; x") == "sign-in required; x", "only suppressed while the next step already says it")
        expect(ProfileCopy.problemLine(authState: "enrolled", problem: nil) == nil, "nothing to show")

        // A socket path is not a message for a first-run user.
        let socketError = "could not connect to /Users/x/.mcpruntime/run/adapterd.sock: No such file or directory"
        expect(ProfileCopy.statusError(raw: socketError, installed: false) == nil, "not installed: the empty state already explains it")
        expect(ProfileCopy.statusError(raw: socketError, installed: true)?.contains("not answering") == true, "installed but silent: say so, no socket path")
        expect(ProfileCopy.statusError(raw: socketError, installed: true)?.contains("adapterd.sock") == false, "socket path hidden")
        expect(ProfileCopy.statusError(raw: "unexpected response", installed: false) == "unexpected response", "other errors pass through")
        expect(AdapterCommands.signInHint.contains("--api-url <platform-url>"), "on-screen hint shows the placeholder")
        expect(AdapterState.label("enrolled") == "Enrolled", "enrolled label")
        expect(AdapterState.label("sign_in_required") == "Authorization required", "sign-in label")
        expect(AdapterState.label("renewal_failed") == "Renewal failed", "renewal label")
        expect(AdapterState.label("enrolling") == "Not enrolled", "daemon-emitted states keep the Not enrolled label")
        expect(AdapterState.label("listener_conflict") == "Not enrolled", "listener conflict keeps its label")
        expect(AdapterState.label("brand_new") == "Unknown (brand_new)", "unrecognised states show the raw value")
        expect(AdapterState.nextStep("renewal_failed").contains("Sign in again with \(AdapterCommands.signInHint)"), "renewal hint tells the user to sign in")
        expect(AdapterState.nextStep("other").contains("adapter service") && !AdapterState.nextStep("other").contains("daemon"), "default hint avoids daemon jargon")
        expect(!AdapterState.nextStep("sign_in_required").contains("remove this profile"), "no unproven Agent ID advice")
        expect(AdapterState.nextStep("enrolled").contains("local URL"), "enrolled hint")
        draft.server = ""
        expect(draft.validationMessage == "Enter the server's platform name.", "server name message")
        print("Profile form and timestamp checks passed")
    }

    private static func expect(_ condition: @autoclosure () -> Bool, _ message: String) {
        if !condition() { fatalError(message) }
    }
}
