import Foundation

struct ProfileDraft {
    var server: String
    var agent: String
    var namespace: String
    var runtimeURL: String
    var exactEndpoint: Bool

    var serverName: String { server.trimmingCharacters(in: .whitespacesAndNewlines) }
    var agentID: String { ProfileDraft.trimmedAgentID(agent) }

    static func trimmedAgentID(_ raw: String) -> String { raw.trimmingCharacters(in: .whitespacesAndNewlines) }

    /// The Agent ID rule shared by the Add sheet and Edit profile.
    static func agentValidationMessage(_ raw: String) -> String? {
        trimmedAgentID(raw).isEmpty ? "Enter the active Agent ID from your platform's Agents page." : nil
    }
    var namespaceName: String { namespace.trimmingCharacters(in: .whitespacesAndNewlines) }

    var localSlug: String {
        let characters = serverName.lowercased().compactMap { character -> Character? in
            if character.isASCII && (character.isLetter || character.isNumber || character == "-") { return character }
            if character == "_" || character == "." || character == " " { return "-" }
            return nil
        }
        return String(characters).trimmingCharacters(in: CharacterSet(charactersIn: "-"))
    }

    var endpoint: String? {
        let raw = runtimeURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard var components = URLComponents(string: raw),
              let scheme = components.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let host = components.host, !host.isEmpty,
              components.user == nil, components.password == nil, components.fragment == nil else { return nil }
        if !exactEndpoint {
            components.path = components.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
            components.path = "/" + (components.path.isEmpty ? "" : components.path + "/") + serverName + "/mcp"
        }
        return components.url?.absoluteString
    }

    var validationMessage: String? {
        if serverName.isEmpty { return "Enter the server's platform name." }
        if localSlug.isEmpty || localSlug == "mcp" { return "Choose a server name that can be used in a local MCP path." }
        if serverName.contains(where: { "/?#".contains($0) }) { return "Enter the server name separately from its MCP URL." }
        if let message = ProfileDraft.agentValidationMessage(agent) { return message }
        if endpoint == nil { return "Enter an HTTP or HTTPS MCP URL with a host and no embedded credentials or fragment." }
        return nil
    }
}

/// Commands the app shows or copies. `mcp-runtime auth login` requires
/// `--api-url`, so a bare `auth login` fails the moment it is pasted.
enum AdapterCommands {
    static let hostedPlatformURL = "https://platform.mcpruntime.org"
    static let signInHint = "mcp-runtime auth login --api-url <platform-url>"

    static func signIn(platformURL: String? = nil) -> String {
        let trimmed = (platformURL ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return "mcp-runtime auth login --api-url " + (trimmed.isEmpty ? hostedPlatformURL : trimmed)
    }
}

/// Profile-card wording that depends on more than one field.
enum ProfileCopy {
    /// nil hides the line. A profile that only needs a sign-in has no session to
    /// check the platform with, so "did not answer" would blame the network.
    static func upstreamLine(upstreamReachable: Bool?, authState: String) -> String? {
        if authState == "sign_in_required" && upstreamReachable != true { return nil }
        switch upstreamReachable {
        case true?: return "Platform host answered the last check"
        case false?: return "Platform host did not answer the last check"
        default: return "Platform host has not been checked yet"
        }
    }

    /// The status poll failed. A refused or missing control socket just means the
    /// service is not running: say that, or nothing when the page already does.
    static func statusError(raw: String, installed: Bool) -> String? {
        let unreachable = raw.contains("could not connect to") || raw.contains("No such file or directory") || raw.contains("Connection refused")
        guard unreachable else { return raw }
        return installed ? "The adapter service is installed but not answering. Choose Start, or open Logs." : nil
    }

    /// The raw error under a card. While the next step already says to sign in,
    /// repeating "sign-in required; run ..." as a red error adds nothing.
    static func problemLine(authState: String, problem: String?) -> String? {
        guard let problem = problem, !problem.isEmpty else { return nil }
        if authState == "sign_in_required" && problem.lowercased().hasPrefix("sign-in required") { return nil }
        return problem
    }
}

/// One mapping from the daemon's authentication state to the label and
/// next-step hint shown in both the main window and Inspect.
enum AdapterState {
    static func label(_ state: String) -> String {
        switch state {
        case "enrolled": return "Enrolled"
        case "sign_in_required": return "Authorization required"
        case "renewal_failed": return "Renewal failed"
        case "", "not_enrolled", "enrolling", "certificate_ready", "request_accepted", "denied", "listener_conflict":
            return "Not enrolled"
        default: return "Unknown (\(state))"
        }
    }

    static func nextStep(_ state: String) -> String {
        switch state {
        case "enrolled":
            return "Connect your agent to the local URL. Reconnect refreshes this profile’s connection."
        case "sign_in_required":
            return "Sign in with \(AdapterCommands.signInHint) and verify this agent has a matching access grant, then choose Reconnect."
        case "renewal_failed":
            return "The session certificate could not be renewed. Sign in again with \(AdapterCommands.signInHint), then choose Reconnect. Inspect shows the safe details."
        default:
            return "Choose Reconnect to enroll this profile with the adapter service."
        }
    }
}

enum AdapterTimestamp {
    static func date(_ raw: String) -> Date? {
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return fractional.date(from: raw) ?? ISO8601DateFormatter().date(from: raw)
    }
}
