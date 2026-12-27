package core

import (
	"testing"

	"github.com/spf13/pflag"
)

func newIdentityFlags() (*pflag.FlagSet, *string, *string, *string) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	human := fs.String("human-id", "", "")
	agent := fs.String("agent-id", "", "")
	team := fs.String("team-id", "", "")
	AliasFlags(fs, IdentityFlagAliases)
	return fs, human, agent, team
}

func TestAliasFlagsAcceptsShortSpellings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		wantHuman string
		wantAgent string
		wantTeam  string
	}{
		{name: "canonical names", args: []string{"--human-id", "h1", "--agent-id", "a1", "--team-id", "t1"}, wantHuman: "h1", wantAgent: "a1", wantTeam: "t1"},
		{name: "aliases", args: []string{"--human", "h2", "--agent", "a2", "--team", "t2"}, wantHuman: "h2", wantAgent: "a2", wantTeam: "t2"},
		{name: "alias with equals", args: []string{"--agent=a3"}, wantAgent: "a3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, human, agent, team := newIdentityFlags()
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse(%v): %v", tc.args, err)
			}
			if *human != tc.wantHuman || *agent != tc.wantAgent || *team != tc.wantTeam {
				t.Fatalf("human/agent/team = %q/%q/%q, want %q/%q/%q", *human, *agent, *team, tc.wantHuman, tc.wantAgent, tc.wantTeam)
			}
		})
	}
}

func TestAliasFlagsStillRejectsUnknownFlags(t *testing.T) {
	fs, _, _, _ := newIdentityFlags()
	if err := fs.Parse([]string{"--tenant", "x"}); err == nil {
		t.Fatal("expected an unknown flag error for a name that is not an alias")
	}
}

func TestAliasFlagsKeepsExistingNormalization(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	fs.SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "legacy-name" {
			name = "agent-id"
		}
		return pflag.NormalizedName(name)
	})
	agent := fs.String("agent-id", "", "")
	AliasFlags(fs, IdentityFlagAliases)
	if err := fs.Parse([]string{"--legacy-name", "a1"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if *agent != "a1" {
		t.Fatalf("agent-id = %q, want a1 via the previous normalizer", *agent)
	}
}
