package main

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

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
)

// errorHint returns the next step to print under a failed command's error, or
// "" when there is nothing useful to add. It never changes the error itself.
func errorHint(cmd *cobra.Command, err error) string {
	if err == nil || cmd == nil {
		return ""
	}
	message := err.Error()
	if usageErrorPattern.MatchString(message) {
		return "Usage: " + cmd.UseLine() + "\nSee: " + cmd.CommandPath() + " --help"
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
		return "Check the name and --namespace with the matching list command. Team servers live in mcp-team-<slug>."
	case strings.HasPrefix(status, "5"):
		return "The platform could not complete the request. Run `mcp-runtime status`, then try again."
	}

	var urlErr *url.Error
	if errors.As(err, &urlErr) && strings.Contains(urlErr.URL, "/api/") && !errors.Is(err, context.Canceled) {
		return "Cannot reach the platform API. Run `mcp-runtime auth status` to check the URL, then `mcp-runtime status`."
	}
	return ""
}
