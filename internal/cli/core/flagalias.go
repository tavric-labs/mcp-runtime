package core

import "github.com/spf13/pflag"

// IdentityFlagAliases maps the short identity spellings to the canonical
// --human-id, --agent-id and --team-id flags.
var IdentityFlagAliases = map[string]string{
	"human": "human-id",
	"agent": "agent-id",
	"team":  "team-id",
}

// AliasFlags makes fs accept each key of aliases as another spelling of the
// flag it maps to. The alias is hidden from help; only the canonical flag
// appears there.
func AliasFlags(fs *pflag.FlagSet, aliases map[string]string) {
	prev := fs.GetNormalizeFunc()
	fs.SetNormalizeFunc(func(f *pflag.FlagSet, name string) pflag.NormalizedName {
		if to, ok := aliases[name]; ok {
			name = to
		}
		return prev(f, name)
	})
}
