package main

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"mcp-runtime/internal/cli/authfile"
)

const loginCommand = "mcp-runtime auth login --api-url <platform-url>"

var (
	// usageErrorPattern matches Cobra's argument and flag validation messages.
	usageErrorPattern = regexp.MustCompile(`^(accepts .*arg\(s\)|requires at least \d+ arg\(s\)|required flag\(s\) |unknown (shorthand )?flag|flag needs an argument|invalid argument )`)
	// apiStatusPattern matches the platform API client's error forms.
	apiStatusPattern = regexp.MustCompile(`API (?:returned HTTP )?(\d{3})`)
	// otherHTTP401Pattern matches 401s that come from somewhere other than the platform API.
	otherHTTP401Pattern = regexp.MustCompile(`(initialize|tools/list|server/discover|discovery|preflight) returned HTTP 401`)
	// kubeConnectionPattern matches client-go and kubectl messages for a missing or unreachable kube configuration.
	kubeConnectionPattern = regexp.MustCompile(`(?i)no configuration has been provided|current-context is not set|invalid configuration: no|unable to connect to the server|the connection to the server .* was refused|couldn't get current server API group list`)
)

var unknownFlagPattern = regexp.MustCompile(`^unknown flag: --([A-Za-z0-9][A-Za-z0-9-]*)$`)

// unknownFlagSuggestion points at the real flag a user most likely meant when
// related commands spell it differently (for example --agent-id and --agent).
// It only matches a flag whose name is a prefix of the typed one or the other
// way round, so it never guesses between unrelated flags.
func unknownFlagSuggestion(cmd *cobra.Command, message string) string {
	match := unknownFlagPattern.FindStringSubmatch(message)
	if match == nil {
		return ""
	}
	typed := match[1]
	var names []string
	collect := func(f *pflag.Flag) { names = append(names, f.Name) }
	cmd.Flags().VisitAll(collect)
	cmd.InheritedFlags().VisitAll(collect)
	if typed == "team" {
		for _, name := range names {
			if name == "namespace" {
				return "Team servers live in mcp-team-<slug>; use --namespace mcp-team-<slug>."
			}
		}
	}
	for _, name := range names {
		if name == "help" || len(name) < 3 {
			continue
		}
		if strings.HasPrefix(typed, name) || strings.HasPrefix(name, typed) {
			return "Did you mean --" + name + "?"
		}
	}
	return ""
}

// errorHint returns the next step to print under a failed command's error, or
// "" when there is nothing useful to add. It never changes the error itself.
func errorHint(cmd *cobra.Command, err error) string {
	if err == nil || cmd == nil {
		return ""
	}
	message := err.Error()
	if usageErrorPattern.MatchString(message) {
		hint := "Usage: " + cmd.UseLine() + "\nSee: " + cmd.CommandPath() + " --help"
		if suggestion := unknownFlagSuggestion(cmd, message); suggestion != "" {
			hint = suggestion + "\n" + hint
		}
		return hint
	}
	if strings.HasPrefix(message, "unknown command ") {
		return "See: " + cmd.CommandPath() + " --help"
	}

	saysHowToLogin := strings.Contains(message, "auth login")
	if errors.Is(err, authfile.ErrNotFound) {
		if saysHowToLogin {
			return ""
		}
		return "Run: " + loginCommand
	}

	status := ""
	if match := apiStatusPattern.FindStringSubmatch(message); match != nil {
		status = match[1]
	}
	// `status` and `auth login` already explain their own failures, so do not
	// point people back at the command they just ran.
	isStatus := cmd.Name() == "status" && cmd.Parent() == cmd.Root()
	isLogin := cmd.Name() == "login"

	rejected := status == "401" || (strings.Contains(message, "HTTP 401") && !otherHTTP401Pattern.MatchString(message))
	switch {
	case rejected:
		if saysHowToLogin || isLogin {
			return ""
		}
		return "Your saved sign-in was rejected or expired. Run: " + loginCommand
	case status == "403":
		return "You do not have permission. Run `mcp-runtime auth status` to check the account, or ask a team owner or administrator."
	case isStatus:
		return ""
	case status == "404":
		return notFoundHint(cmd)
	case strings.HasPrefix(status, "5"):
		return "The platform could not complete the request. Run `mcp-runtime status`, then try again."
	}

	if kubeConnectionPattern.MatchString(message) {
		return "Cannot reach a Kubernetes cluster. Run `kubectl config current-context` and `kubectl cluster-info` to see which cluster this command would use. Platform users do not need Kubernetes: run `mcp-runtime status` instead."
	}

	var urlErr *url.Error
	if errors.As(err, &urlErr) && strings.Contains(urlErr.URL, "/api/") && !errors.Is(err, context.Canceled) {
		return "Cannot reach the platform API. Run `mcp-runtime auth status` to check the URL, then `mcp-runtime status`."
	}
	return ""
}

// notFoundHint says how to find the right name. It names the sibling list
// command only when the parent group really has a `list` subcommand (with its
// own usage, including any required arguments), and mentions --namespace only
// when the command has that flag.
func notFoundHint(cmd *cobra.Command) string {
	hint := "Check the name."
	if parent := cmd.Parent(); parent != nil && parent != cmd.Root() {
		for _, sibling := range parent.Commands() {
			if sibling.Name() == "list" {
				hint = "Check the name. See what exists with: " + parent.CommandPath() + " " + strings.TrimSpace(sibling.Use)
				break
			}
		}
	}
	if cmd.Flag("namespace") != nil {
		hint += " Check --namespace too; team servers live in mcp-team-<slug>."
	}
	return hint
}
