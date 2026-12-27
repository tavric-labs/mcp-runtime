# Local adapter: profile file and control API field names

This note is for machines that already run the local adapter service from an
earlier build. A fresh install needs none of it.

The adapter service's saved profiles (`~/.mcpruntime/adapterd/profiles.json`)
and its control API (the socket used by `mcp-runtime adapter service …` and the
macOS Dock app) name their fields in snake_case, like the platform API. The
control protocol number is 2. There is no reader for the earlier camelCase
names: the service refuses an earlier file and names the first field it does
not recognise. It does not rewrite or delete the file.

The CLI, the service and the Dock app must come from the same build. The Dock
app bundles its helper, so installing the new app replaces both.

## Convert an existing profiles file

Secrets are not in this file; they stay in `secrets.json` or the keychain and
are keyed by profile id, which the conversion keeps.

1. Stop the adapter service the way you normally do.
2. Keep a copy and rename the fields:

   ```bash
   cd ~/.mcpruntime/adapterd
   cp -p profiles.json profiles.json.before-snake-case
   jq 'map(with_entries(.key |= ({
     platformUrl: "platform_url", runtimeUrl: "runtime_url",
     sessionExpires: "session_expires", trustDomain: "trust_domain",
     createdAt: "created_at", certExpires: "cert_expires",
     authState: "auth_state", oauthRequired: "oauth_required",
     lastError: "last_error", renewalError: "renewal_error"
   }[.] // .)))' profiles.json.before-snake-case > profiles.json.new
   chmod 600 profiles.json.new && mv profiles.json.new profiles.json
   ```

3. Install the new CLI and Dock app, then start the service.
4. Verify: `mcp-runtime adapter service status` lists the same profiles, and an
   agent's existing local URL still answers.

To go back, stop the service, restore `profiles.json.before-snake-case` over
`profiles.json` and reinstall the earlier build.

Removing the file and adding the profiles again also works, but it issues new
local URLs and tokens, so every agent's configuration must be updated.
