// Package auth owns routing for the auth top-level command.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mcp-runtime/internal/cli/clitrace"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"golang.org/x/term"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

// apiTestHook, if set, runs instead of the default API probe (unit tests only).
var apiTestHook func(ctx context.Context, apiBaseURL, token string) error

// httpDoHook, if set, runs HTTP requests instead of the default client (unit tests only).
var httpDoHook func(req *http.Request) (*http.Response, error)

// passwordPrompt reads a password without echoing it. Tests replace it to
// exercise the password-login branch without depending on a real terminal.
var passwordPrompt = func(stderr io.Writer) (string, error) {
	stdinFD, err := terminalFD(os.Stdin.Fd())
	if err != nil || !term.IsTerminal(stdinFD) {
		return "", core.NewWithBase(core.ErrAuthTTYRequired, "password login needs an interactive terminal (TTY) to prompt securely. For non-interactive login, prefer an API key with --token-stdin (keeps it out of shell history); --email with --password also works but exposes the password in history and the process list")
	}
	fmt.Fprint(stderr, "Enter platform account password: ")
	password, err := term.ReadPassword(stdinFD)
	fmt.Fprintln(stderr)
	if err != nil {
		return "", core.WrapWithBase(core.ErrAuthReadTokenFailed, err, fmt.Sprintf("read password: %v", err))
	}
	return string(password), nil
}

type manager struct {
	logger *zap.Logger
}

type loginFlags struct {
	apiURL         string
	email          string
	username       string
	password       string
	token          string
	tokenFromStdin bool
	registryHost   string
	profile        string
	skipVerify     bool
}

func newManager(runtime *core.Runtime) *manager {
	return &manager{logger: runtime.Logger()}
}

// New returns the auth command.
func New(runtime *core.Runtime) *cobra.Command {
	m := newManager(runtime)
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Sign in to the platform and manage saved profiles",
		Long: `Sign in to the MCP Runtime platform with email and password or an API key, and manage
saved profiles. This signs you in to the platform, not to Kubernetes.

Use this for day-to-day publishing and access work. Cluster install and admin work use
Kubernetes and the cluster commands.

The API key is stored in a local file (mode 0600) under the user config directory, unless you set ` + authfile.EnvAPIToken + `.

Optional environment:
  ` + authfile.EnvAPIURL + `      default platform URL for login, e.g. https://platform.example.com
  ` + authfile.EnvAPIToken + `    use this API key; overrides the saved one
  ` + authfile.EnvAPIProfile + `  select a saved profile
  MCP_RUNTIME_CONFIG_DIR    override the config directory (default ~/.mcpruntime)`,
		Example: `  mcp-runtime auth login --api-url <platform-url>
  mcp-runtime auth status
  mcp-runtime auth use <profile>
  mcp-runtime auth check
  mcp-runtime auth remove <profile>`,
	}

	cmd.AddCommand(m.NewLoginCmd())
	cmd.AddCommand(m.NewLogoutCmd())
	cmd.AddCommand(m.NewUseCmd())
	cmd.AddCommand(m.NewRemoveCmd())
	cmd.AddCommand(m.NewCheckCmd())
	cmd.AddCommand(m.NewStatusCmd())
	cmd.AddCommand(newProviderCheckCmd())
	return cmd
}

func (m *manager) NewLoginCmd() *cobra.Command {
	var f loginFlags
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the platform and save a profile",
		Long: `Sign in to the platform and save the credentials as a profile on this machine.
Run this first, before commands that talk to the platform.

Choose one way to sign in:
  Email and password  pass --email; you are asked for the password with hidden input.
  API key             create one on the console API keys page, then paste it at the
                      prompt or send it with --token-stdin.

--api-url (or ` + authfile.EnvAPIURL + `) is required. Include the scheme, for example https://.

Next: mcp-runtime status`,
		Example: `  mcp-runtime auth login --api-url <platform-url> --email you@example.com
  mcp-runtime auth login --api-url <platform-url>
  mcp-runtime auth login --api-url <platform-url> --token-stdin < key.txt`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return m.runLogin(cmd, f)
		},
	}

	cmd.Flags().StringVar(&f.apiURL, "api-url", os.Getenv(authfile.EnvAPIURL), "Platform URL, required (scheme and host, no /api path)")
	cmd.Flags().StringVar(&f.email, "email", "", "Platform account email for password login")
	cmd.Flags().StringVar(&f.username, "username", "", "Alias for --email")
	cmd.Flags().StringVar(&f.password, "password", "", "Platform account password (visible in shell history and the process list; omit with --email to be asked with hidden input)")
	cmd.Flags().StringVar(&f.token, "token", "", "API key (visible in shell history and the process list; prefer --token-stdin or the prompt)")
	cmd.Flags().BoolVar(&f.tokenFromStdin, "token-stdin", false, "Read the API key from stdin (non-interactive)")
	cmd.Flags().StringVar(&f.registryHost, "registry-host", "", "Image registry host:port to use with docker (optional)")
	cmd.Flags().StringVar(&f.profile, "profile", "", "Profile name to save as (defaults to admin, the email local part, or default)")
	cmd.Flags().BoolVar(&f.skipVerify, "skip-verify", false, "Save the API key without checking it with the platform")

	return cmd
}

func (m *manager) runLogin(cmd *cobra.Command, f loginFlags) error {
	stdout := io.Writer(os.Stdout)
	stderr := io.Writer(os.Stderr)
	if cmd != nil {
		stdout = cmd.OutOrStdout()
		stderr = cmd.ErrOrStderr()
	}

	apiURL := strings.TrimSpace(f.apiURL)
	if apiURL == "" {
		msg := fmt.Sprintf("api URL is required (set --api-url or %s)\nExample: mcp-runtime auth login --api-url https://platform.example.com --email you@example.com", authfile.EnvAPIURL)
		return core.NewWithBase(core.ErrAuthAPIURLRequired, msg)
	}
	apiURL = platformapi.NormalizeBaseURL(apiURL)
	if apiURL == "" {
		return core.NewWithBase(core.ErrAuthAPIURLInvalid, "api URL must include scheme and host")
	}

	// A URL without a scheme fails later as "unsupported protocol scheme"; say how to fix it.
	schemeHint := ""
	if !strings.Contains(apiURL, "://") {
		schemeHint = "\nInclude the scheme, for example https://platform.example.com"
	}

	loginEmail, err := core.ResolveEmailAlias(f.email, f.username)
	if err != nil {
		return err
	}

	var token, loginRole string
	if loginEmail != "" || strings.TrimSpace(f.password) != "" {
		if loginEmail == "" {
			return core.NewWithBase(core.ErrAuthEmailPasswordRequired, "email and password are both required for password login")
		}
		password := f.password
		if strings.TrimSpace(password) == "" {
			password, err = passwordPrompt(stderr)
			if err != nil {
				return err
			}
			if strings.TrimSpace(password) == "" {
				return core.NewWithBase(core.ErrAuthTokenRequired, "password is required: type it at the hidden prompt, or pass --password (visible in shell history and the process list)")
			}
		}
		tok, role, err := loginPlatformPassword(context.Background(), apiURL, loginEmail, password)
		if err != nil {
			return core.WrapWithBase(core.ErrAuthPlatformLoginFailed, err, fmt.Sprintf("platform login failed: %v%s", err, schemeHint))
		}
		token = tok
		loginRole = role
		f.skipVerify = true // the password login above already checked the account
	} else if f.tokenFromStdin {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return core.WrapWithBase(core.ErrAuthReadStdinFailed, err, fmt.Sprintf("read stdin: %v", err))
		}
		token = strings.TrimSpace(string(b))
	} else if strings.TrimSpace(f.token) != "" {
		token = strings.TrimSpace(f.token)
	} else {
		stdinFD, err := terminalFD(os.Stdin.Fd())
		if err != nil || !term.IsTerminal(stdinFD) {
			return core.NewWithBase(core.ErrAuthTTYRequired, "not a TTY (no interactive terminal): prefer --token-stdin (for example: mcp-runtime auth login --api-url <platform-url> --token-stdin < key.txt); --token, or --email with --password, also work but leave secrets in shell history and the process list. Or run in an interactive terminal")
		}
		fmt.Fprint(stderr, "Enter platform API key (create one on the console API keys page): ")
		tok, err := term.ReadPassword(stdinFD)
		fmt.Fprintln(stderr)
		if err != nil {
			return core.WrapWithBase(core.ErrAuthReadTokenFailed, err, fmt.Sprintf("read API key: %v", err))
		}
		token = strings.TrimSpace(string(tok))
	}
	if token == "" {
		return core.NewWithBase(core.ErrAuthTokenRequired, "API key is required: paste it at the prompt, send it with --token-stdin, or pass --token. Create one on the console API keys page")
	}

	// Password login has already been checked by the platform.
	unverified := f.skipVerify && loginEmail == ""

	if !f.skipVerify {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if apiTestHook != nil {
			err = apiTestHook(ctx, apiURL, token)
		} else {
			err = verifyPlatformAPIToken(ctx, apiURL, token)
		}
		if err != nil {
			return core.WrapWithBase(core.ErrAuthTokenVerificationFailed, err, fmt.Sprintf("API key could not be verified: %v%s", err, schemeHint))
		}
	}

	path, err := authfile.FilePath()
	if err != nil {
		return err
	}
	profile := loginProfileName(f.profile, loginEmail, loginRole)
	c := authfile.CredentialAccount{
		APIBaseURL:   apiURL,
		Token:        token,
		Role:         loginRole,
		RegistryHost: defaultRegistryHostForLogin(apiURL, f.registryHost),
		Username:     loginEmail,
	}
	if err := authfile.SaveProfile(path, profile, c); err != nil {
		return err
	}
	if m.logger != nil {
		m.logger.Info("saved platform credentials", zap.String("api", apiURL), zap.String("path", path), zap.String("profile", profile))
	}
	switch {
	case unverified:
		fmt.Fprintf(stdout, "Saved credentials for %s without verifying them\n", apiURL)
	case loginEmail != "":
		fmt.Fprintf(stdout, "Signed in to %s as %s\n", apiURL, loginEmail)
	default:
		fmt.Fprintf(stdout, "Signed in to %s\n", apiURL)
	}
	fmt.Fprintf(stdout, "Platform credentials saved to %s\n", path)
	fmt.Fprintf(stdout, "Current profile: %s\n", profile)
	if c.RegistryHost != "" {
		fmt.Fprintf(stdout, "Registry host recorded: %s\n", c.RegistryHost)
	}
	fmt.Fprintln(stderr, "Next: mcp-runtime status, then mcp-runtime server list")
	return nil
}

func loginProfileName(explicit, email, role string) string {
	if profile := authfile.NormalizeProfileName(explicit); profile != "" {
		return profile
	}
	if strings.EqualFold(strings.TrimSpace(role), "admin") {
		return "admin"
	}
	email = strings.TrimSpace(email)
	if local, _, ok := strings.Cut(email, "@"); ok {
		if profile := authfile.NormalizeProfileName(local); profile != "" {
			return profile
		}
	}
	if profile := authfile.NormalizeProfileName(email); profile != "" {
		return profile
	}
	return "default"
}

func defaultRegistryHostForLogin(apiURL, explicit string) string {
	if host := strings.TrimSpace(explicit); host != "" {
		return host
	}
	u, err := url.Parse(strings.TrimSpace(apiURL))
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" || host == "localhost" || host == "127.0.0.1" {
		return ""
	}
	if strings.HasPrefix(host, "platform.") {
		host = "registry." + strings.TrimPrefix(host, "platform.")
	}
	if port := strings.TrimSpace(u.Port()); port != "" {
		return host + ":" + port
	}
	return host
}

func (m *manager) NewLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Delete all saved platform profiles on this machine",
		Long: `Delete every saved platform profile on this machine, not only the current one.
To switch to another profile instead, run: mcp-runtime auth use <profile>

This does not revoke API keys on the platform, and it does not unset ` + authfile.EnvAPIToken + `.`,
		Example: `  mcp-runtime auth logout`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := authfile.FilePath()
			if err != nil {
				return err
			}
			if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
				fmt.Fprintf(cmd.OutOrStdout(), "No saved credentials at %s; nothing to remove.\n", path)
				if strings.TrimSpace(os.Getenv(authfile.EnvAPIToken)) != "" {
					fmt.Fprintln(cmd.OutOrStdout(), authfile.EnvAPIToken+" is still set and will still be used.")
				}
				return nil
			}
			if err := authfile.Remove(path); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged out from the platform (local credentials removed from %s).\n", path)
			if strings.TrimSpace(os.Getenv(authfile.EnvAPIToken)) != "" {
				fmt.Fprintln(cmd.OutOrStdout(), authfile.EnvAPIToken+" is still set and will still be used.")
			}
			return nil
		},
	}
}

func (m *manager) NewUseCmd() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "use <profile>",
		Short: "Switch to another saved platform profile",
		Long: `Make a saved profile the current one. Later commands use its platform URL and API key.
To list saved profiles, run: mcp-runtime auth status

By default this only edits local settings. With --check, the profile's API key is first
verified with its platform, and the current profile is left unchanged if it is rejected.`,
		Example: `  mcp-runtime auth use admin
  mcp-runtime auth use admin --check`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := authfile.FilePath()
			if err != nil {
				return err
			}
			profile := authfile.NormalizeProfileName(args[0])
			if profile == "" {
				return errors.New("profile is required")
			}
			if check {
				c, err := authfile.Load(path)
				if err != nil {
					return err
				}
				account, resolved, err := c.SelectedAccount(profile)
				if err != nil {
					return err
				}
				ctx := cmd.Context()
				if ctx == nil {
					ctx = context.Background()
				}
				if err := verifyPlatformAPIToken(ctx, account.APIBaseURL, account.Token); err != nil {
					return fmt.Errorf("profile %q was not selected: %w", resolved, err)
				}
			}
			if err := authfile.SelectProfile(path, profile); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Current platform profile: %s\n", profile)
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "Verify the profile's API key with the platform before switching")
	return cmd
}

func (m *manager) NewRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <profile>",
		Short: "Delete one saved platform profile",
		Long: `Delete one saved profile from this machine and leave the others in place.
The current profile cannot be removed while others exist: switch first with
mcp-runtime auth use <profile>. Removing the only profile deletes the credentials file.

This does not revoke the API key on the platform.`,
		Example: `  mcp-runtime auth remove old-profile`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := authfile.FilePath()
			if err != nil {
				return err
			}
			profile := authfile.NormalizeProfileName(args[0])
			if err := authfile.RemoveProfile(path, profile); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed platform profile: %s (the API key was not revoked on the platform)\n", profile)
			return nil
		},
	}
}

func (m *manager) NewCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check [profile...]",
		Short: "Check saved profiles' API keys with their platforms",
		Long: `Contact each saved profile's platform and report whether its API key is accepted:
ok, rejected (the platform refused the key; log in again or run auth remove), or
unreachable (the platform could not be contacted). The current profile is marked *.
With no arguments every saved profile is checked. The command fails if any key is
rejected; unreachable platforms are reported but do not fail it.`,
		Example: `  mcp-runtime auth check
  mcp-runtime auth check admin acme`,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := authfile.FilePath()
			if err != nil {
				return err
			}
			c, err := authfile.Load(path)
			if err != nil {
				if errors.Is(err, authfile.ErrNotFound) {
					return errors.New("not logged in; run `mcp-runtime auth login --api-url <platform-url>`")
				}
				return err
			}
			names := c.ProfileNames()
			if len(args) > 0 {
				names = names[:0]
				for _, a := range args {
					n := authfile.NormalizeProfileName(a)
					if _, ok := c.Accounts[n]; !ok {
						return fmt.Errorf("profile %q not found; saved profiles: %s", n, strings.Join(c.ProfileNames(), ", "))
					}
					names = append(names, n)
				}
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			out := cmd.OutOrStdout()
			rejected := 0
			fmt.Fprintf(out, "  %-30s %-40s %s\n", "PROFILE", "PLATFORM", "STATUS")
			for _, n := range names {
				acct := c.Accounts[n]
				status := "ok"
				if err := verifyPlatformAPIToken(ctx, acct.APIBaseURL, acct.Token); err != nil {
					if errors.Is(err, core.ErrAuthServerRejectedToken) {
						status, rejected = "rejected", rejected+1
					} else {
						status = "unreachable"
					}
				}
				mark := " "
				if n == authfile.NormalizeProfileName(c.Current) {
					mark = "*"
				}
				fmt.Fprintf(out, "%s %-30s %-40s %s\n", mark, n, acct.APIBaseURL, status)
			}
			if rejected > 0 {
				return fmt.Errorf("%d profile(s) have a rejected API key; log in again or run `mcp-runtime auth remove <profile>`", rejected)
			}
			return nil
		},
	}
}

func (m *manager) NewStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show saved sign-in details without contacting the platform",
		Long: `Show which API key and profile the CLI will use, with the key masked.
This reads local settings only and does not check that the key still works.
To check it, run: mcp-runtime status`,
		Example: `  mcp-runtime auth status`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stdout := cmd.OutOrStdout()
			if t := strings.TrimSpace(os.Getenv(authfile.EnvAPIToken)); t != "" {
				fmt.Fprintln(stdout, "An API key is set in "+authfile.EnvAPIToken+" and overrides any saved key.")
			} else {
				p, perr := authfile.FilePath()
				if perr == nil {
					if _, fErr := os.Stat(p); fErr == nil {
						fmt.Fprintln(stdout, "Credentials file: "+p)
					} else {
						fmt.Fprintln(stdout, "Credentials file: "+p+" (not present)")
					}
				}
			}
			tok, api, src, rerr := authfile.ResolveToken()
			if rerr != nil {
				if errors.Is(rerr, authfile.ErrNotFound) {
					fmt.Fprintln(stdout, "Not logged in. Run `mcp-runtime auth login --api-url <platform-url>` or set "+authfile.EnvAPIToken+".")
					return nil
				}
				return rerr
			}
			keyState := "saved"
			if src == authfile.EnvAPIToken {
				keyState = "set"
			}
			fmt.Fprintf(stdout, "Status: API key %s (not checked with the platform; run `mcp-runtime status` to check it)\n", keyState)
			fmt.Fprintln(stdout, "  source:", src)
			if api != "" {
				fmt.Fprintln(stdout, "  API base URL:", api)
			} else {
				fmt.Fprintln(stdout, "  API base URL: (set --api-url on login or "+authfile.EnvAPIURL+")")
			}
			if c, cErr := fileCredentialsIfRelevant(); cErr == nil && c != nil {
				account, profile, aErr := c.SelectedAccount(os.Getenv(authfile.EnvAPIProfile))
				if aErr == nil {
					if profile != "" {
						fmt.Fprintln(stdout, "  profile:", profile)
					}
					if account.RegistryHost != "" {
						fmt.Fprintln(stdout, "  saved registry host:", account.RegistryHost)
					}
					if account.Username != "" {
						fmt.Fprintln(stdout, "  account:", account.Username)
					}
					if account.Role != "" {
						fmt.Fprintln(stdout, "  role (from saved file):", account.Role)
					}
				}
				if names := c.ProfileNames(); len(names) > 0 {
					fmt.Fprintln(stdout, "  saved profiles:", strings.Join(names, ", "))
				}
			}
			fmt.Fprintln(stdout, "  API key (masked):", authfile.MaskToken(tok))
			return nil
		},
	}
}

func loginPlatformPassword(ctx context.Context, apiBaseURL, email, password string) (token, role string, err error) {
	body, err := json.Marshal(map[string]string{"email": strings.TrimSpace(email), "password": password})
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u := platformapi.NormalizeBaseURL(apiBaseURL) + "/api/v1/auth/login"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-mcp-source", "cli")
	var resp *http.Response
	if httpDoHook != nil {
		resp, err = httpDoHook(req)
	} else {
		resp, err = (&http.Client{Timeout: 30 * time.Second, Transport: clitrace.Transport(nil)}).Do(req)
	}
	if err != nil {
		return "", "", err
	}
	defer drainAndCloseBody(resp.Body)
	var out struct {
		AccessToken string `json:"access_token"`
		User        struct {
			Role string `json:"role"`
		} `json:"user"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", core.NewWithBase(core.ErrAuthLoginHTTPStatus, loginStatusMessage(resp.StatusCode))
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return "", "", core.NewWithBase(core.ErrAuthLoginResponseMissingAccessToken, "login response did not include access_token")
	}
	return strings.TrimSpace(out.AccessToken), strings.TrimSpace(out.User.Role), nil
}

// loginStatusMessage turns a failed password-login status into a cause the user can act on.
func loginStatusMessage(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "email or password was not accepted (HTTP 401)"
	case status == http.StatusTooManyRequests:
		return "too many login attempts (HTTP 429); retry later"
	case status >= 500:
		return fmt.Sprintf("the platform is unavailable (HTTP %d); retry later or check with the platform administrator", status)
	default:
		return fmt.Sprintf("HTTP %d", status)
	}
}

func fileCredentialsIfRelevant() (*authfile.Credentials, error) {
	if strings.TrimSpace(os.Getenv(authfile.EnvAPIToken)) != "" {
		return nil, nil
	}
	path, err := authfile.FilePath()
	if err != nil {
		return nil, err
	}
	return authfile.Load(path)
}

func verifyPlatformAPIToken(ctx context.Context, apiBaseURL, token string) error {
	u := platformapi.NormalizeBaseURL(apiBaseURL) + "/api/v1/auth/me"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", token)
	req.Header.Set("authorization", "Bearer "+token)
	var resp *http.Response
	if httpDoHook != nil {
		resp, err = httpDoHook(req)
	} else {
		client := &http.Client{Timeout: 30 * time.Second, Transport: clitrace.Transport(nil)}
		resp, err = client.Do(req)
	}
	if err != nil {
		return err
	}
	defer drainAndCloseBody(resp.Body)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return core.NewWithBase(core.ErrAuthServerRejectedToken, fmt.Sprintf("server rejected the token (HTTP %d); create a new key on the console API keys page and log in again", resp.StatusCode))
	case http.StatusNotFound:
		return core.NewWithBase(core.ErrAuthAPIURLMayBeWrong, fmt.Sprintf("API URL may be wrong (path returned HTTP 404, expected %q); --api-url is the platform base URL, with no /api path", u))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return core.NewWithBase(core.ErrAuthVerifyRequestFailed, fmt.Sprintf("verify request failed: HTTP %d", resp.StatusCode))
}

func terminalFD(fd uintptr) (int, error) {
	if fd > uintptr(math.MaxInt) {
		return 0, core.NewWithBase(core.ErrAuthFileDescriptorOutOfRange, "file descriptor out of range")
	}
	return int(fd), nil
}

func drainAndCloseBody(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, body)
	_ = body.Close()
}
