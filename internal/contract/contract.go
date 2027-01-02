// Package contract implements `hyphae contract`, the
// machine-readable component interface consumed by Agent24.
package contract

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/urfave/cli/v3"
)

// ContractVersion is "major.minor". Removing, renaming or changing the
// semantics of a command, flag, error code or `hyphae contract` output key
// bumps major; only ADDING a subcommand, flag, error code, provides entry
// or output key bumps minor. This is a release policy for maintainers; no
// code enforces it.
const ContractVersion = "1.7"

// provides is the capability table; keep sorted.
var provides = []string{"message-in", "nostr-dm", "nostr-friend", "nostr-group", "nostr-identity", "nostr-relay"}

type commandInfo struct {
	Path  string   `json:"path"`
	Flags []string `json:"flags"`
}

type errorCodeInfo struct {
	Code string `json:"code"`
	Exit int    `json:"exit"`
}

// Data is the `hyphae contract --json` data.
type Data struct {
	Name            string          `json:"name"`
	ContractVersion string          `json:"contract_version"`
	BinaryVersion   string          `json:"binary_version"`
	Provides        []string        `json:"provides"`
	GlobalFlags     []string        `json:"global_flags"`
	Commands        []commandInfo   `json:"commands"`
	ErrorCodes      []errorCodeInfo `json:"error_codes"`
	// IntentScenarios are the (category, pv) pairs `hyphae intent` supports.
	// EXPERIMENTAL like the intent trial itself (docs/intent-protocol/03, T7).
	IntentScenarios []intent2.ScenarioID `json:"intent_scenarios"`
}

// Cmd is `hyphae contract`.
var Cmd = &cli.Command{
	Name:  "contract",
	Usage: "Print the machine-readable component contract (commands, flags, error codes)",
	Action: func(_ context.Context, c *cli.Command) error {
		d := Build(c.Root())
		common.Emit(common.JSONMode(c), d, func() {
			fmt.Printf("%s contract %s (binary %s)\n", d.Name, d.ContractVersion, d.BinaryVersion)
			fmt.Printf("provides: %s\n", strings.Join(d.Provides, ", "))
			fmt.Printf("global flags: %s\n", strings.Join(d.GlobalFlags, " "))
			for _, ci := range d.Commands {
				fmt.Printf("  %s %s\n", ci.Path, strings.Join(ci.Flags, " "))
			}
			for _, e := range d.ErrorCodes {
				fmt.Printf("  error %s -> exit %d\n", e.Code, e.Exit)
			}
			for _, s := range d.IntentScenarios {
				fmt.Printf("  intent scenario (experimental) %s pv %d\n", s.Category, s.PV)
			}
		})
		return nil
	},
}

// Build computes the contract of the command tree under root.
func Build(root *cli.Command) Data {
	codes := make([]errorCodeInfo, 0, len(common.StableErrorCodes))
	for _, code := range common.StableErrorCodes {
		codes = append(codes, errorCodeInfo{Code: code, Exit: common.ExitCodeFor(code)})
	}
	sort.Slice(codes, func(i, j int) bool { return codes[i].Code < codes[j].Code })
	return Data{
		Name: "hyphae-cli", ContractVersion: ContractVersion, BinaryVersion: root.Version,
		Provides: provides, GlobalFlags: globalFlagNames(root), Commands: walk(root), ErrorCodes: codes,
		IntentScenarios: intent2.Supported(),
	}
}

// walk lists every visible command path with its visible flags. The root is
// not listed; root-level (global) flags go in global_flags, not here.
func walk(root *cli.Command) []commandInfo {
	out := []commandInfo{}
	var rec func(cmd *cli.Command, path string)
	rec = func(cmd *cli.Command, path string) {
		if path != "" {
			out = append(out, commandInfo{Path: path, Flags: flagNames(cmd)})
		}
		for _, sub := range cmd.Commands {
			if sub.Hidden || sub.Name == "help" {
				continue
			}
			p := sub.Name
			if path != "" {
				p = path + " " + sub.Name
			}
			rec(sub, p)
		}
	}
	rec(root, "")
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func flagNames(cmd *cli.Command) []string {
	names := []string{}
	for _, f := range cmd.Flags {
		if vf, ok := f.(cli.VisibleFlag); ok && !vf.IsVisible() {
			continue
		}
		n := f.Names()[0]
		if n == "help" {
			continue
		}
		names = append(names, "--"+n)
	}
	sort.Strings(names)
	return names
}

// globalFlagNames lists the root's visible flags that subcommands inherit.
// Local root flags such as --version are not global.
func globalFlagNames(root *cli.Command) []string {
	inherited := &cli.Command{}
	for _, f := range root.Flags {
		if lf, ok := f.(cli.LocalFlag); !ok || !lf.IsLocal() {
			inherited.Flags = append(inherited.Flags, f)
		}
	}
	return flagNames(inherited)
}
