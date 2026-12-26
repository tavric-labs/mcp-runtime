package main

import (
	"fmt"
	"mcp-runtime/internal/cli/clitrace"
	"os"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"mcp-runtime/internal/cli/access"
	"mcp-runtime/internal/cli/core"
	cliroot "mcp-runtime/internal/cli/root"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
	debug   = false

	// endTrace closes the invocation's root span; commands that fail before
	// PersistentPreRun runs (bad flags) never start one.
	endTrace = func() {}
)

func main() {
	access.SetCLIVersion(version)
	logger, err := newConsoleLogger(debug)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to init logger: %v\n", err)
		os.Exit(1)
	}
	defer logger.Sync()

	initCommands(logger)

	failed, err := rootCmd.ExecuteC()
	endTrace()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		if hint := errorHint(failed, err); hint != "" {
			fmt.Fprintln(os.Stderr, hint)
		}
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:   "mcp-runtime",
	Short: "Publish, govern and observe MCP servers",
	Long: `MCP Runtime deploys Model Context Protocol (MCP) servers, controls which
agents may call which tools, and records tool calls.

Start here:
  1. Sign in and check the platform
       mcp-runtime auth login --api-url <platform-url>
       mcp-runtime status
  2. Publish a server
       mcp-runtime server init <server>
       mcp-runtime server validate
       mcp-runtime server build image <server>
       mcp-runtime server push --image <image>:<tag>
       mcp-runtime server deploy <server> --team <team-slug>
  3. Let an agent use it
       mcp-runtime agent create <team-slug> --name <agent-name>
       mcp-runtime access grant init <grant> --namespace <namespace> --server <server> --agent-id <agent-id> --tool <tool>
       mcp-runtime access grant apply --file grant.yaml
  4. Connect an MCP client through the local adapter
       mcp-runtime adapter proxy --runtime-url <runtime-url> --server <server> --namespace <namespace> --agent-id <agent-id>

The "Platform administration" commands need admin access to the cluster.
In the console: Servers, Agents, Access control.`,
	Version: fmt.Sprintf("%s (commit: %s, built: %s)", version, commit, date),
	// Keep usage enabled during Cobra validation; command wrappers disable it
	// after validation passes so runtime errors do not dump command help.
	SilenceUsage: false,
	// main() prints the error itself, so silence Cobra's own error print to
	// avoid duplicates.
	SilenceErrors: true,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Set debug mode globally so logStructuredError can check it
		core.SetDebugMode(debug)
		endTrace = clitrace.Start(cmd.CommandPath())
		if debug {
			fmt.Fprintf(os.Stderr, "trace_id=%s\n", clitrace.TraceID())
		}
	},
}

func init() {
	rootCmd.PersistentFlags().BoolVar(&debug, "debug", false, "Enable debug mode with structured error logging")
}

func initCommands(logger *zap.Logger) {
	cliroot.AddCommands(rootCmd, logger)
	silenceUsageAfterValidation(rootCmd)
}

func silenceUsageAfterValidation(cmd *cobra.Command) {
	if cmd.RunE != nil {
		runE := cmd.RunE
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return runE(cmd, args)
		}
	}
	if cmd.Run != nil {
		run := cmd.Run
		cmd.Run = func(cmd *cobra.Command, args []string) {
			cmd.SilenceUsage = true
			run(cmd, args)
		}
	}
	for _, child := range cmd.Commands() {
		silenceUsageAfterValidation(child)
	}
}

// newConsoleLogger returns a human-friendly console logger with timestamps and caller info.
// If debug is true, sets log level to Debug to enable all debug logs.
// Otherwise, sets to ErrorLevel so structured error logs (when debug flag is enabled) will show.
func newConsoleLogger(debug bool) (*zap.Logger, error) {
	cfg := zap.NewProductionConfig()
	cfg.Encoding = "console"
	level := zap.ErrorLevel // Error level allows Error logs to show
	if debug {
		level = zap.DebugLevel // Debug level shows all logs
	}
	cfg.Level = zap.NewAtomicLevelAt(level)
	cfg.EncoderConfig = zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "",
		CallerKey:      "",
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalColorLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
	}
	cfg.OutputPaths = []string{"stdout"}
	cfg.ErrorOutputPaths = []string{"stderr"}
	cfg.DisableCaller = true
	cfg.DisableStacktrace = true
	return cfg.Build()
}
