package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/plainwork/boxx/engine/state"
	"github.com/spf13/cobra"
)

var lsJSON bool

var lsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List installed apps and groups",
	RunE: func(c *cobra.Command, args []string) error {
		s, err := state.Load()
		if err != nil {
			return err
		}
		if lsJSON {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "KIND\tSLUG\tHOSTNAME\tPATH\tIMAGE / FOLDER\tLIVE\tDB")

		ssl := keys(s.Singles)
		sort.Strings(ssl)
		for _, k := range ssl {
			a := s.Singles[k]
			fmt.Fprintf(w, "single\t%s\t%s\t/\t%s\t%s\t%s\n",
				a.Slug, hostLabel(a.Hostname, a.Aliases), sourceLabel(a.Image, a.Dev), a.LiveColor, dbLabel(a.DB))
		}

		gks := keys(s.Groups)
		sort.Strings(gks)
		for _, gk := range gks {
			g := s.Groups[gk]
			aks := keys(g.Apps)
			sort.Strings(aks)
			for _, ak := range aks {
				a := g.Apps[ak]
				fmt.Fprintf(w, "group\t%s/%s\t%s\t%s\t%s\t%s\t%s\n",
					g.Slug, a.Slug, hostLabel(g.Hostname, g.Aliases), a.Path, sourceLabel(a.Image, a.Dev), a.LiveColor, dbLabel(g.DB))
			}
		}
		return w.Flush()
	},
}

// hostLabel shows the primary hostname and how many extra hostnames there are.
func hostLabel(primary string, aliases []state.Host) string {
	if len(aliases) == 0 {
		return primary
	}
	return fmt.Sprintf("%s (+%d)", primary, len(aliases))
}

// sourceLabel is what an app runs: its image, or a dev app's folder.
func sourceLabel(image string, dev *state.DevSpec) string {
	if dev == nil {
		return image
	}
	return tildePath(dev.Dir)
}

// tildePath shortens a path under the home folder to ~/….
func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+"/") {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func dbLabel(d *state.DB) string {
	if d == nil {
		return "-"
	}
	return d.Engine + ":" + d.Version
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func init() {
	lsCmd.Flags().BoolVar(&lsJSON, "json", false, "output the full state document as JSON")
	rootCmd.AddCommand(lsCmd)
}
