package cli

import (
	"flag"
	"fmt"
	"path/filepath"
	"text/tabwriter"

	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/gateway"
	"github.com/zhiylee/ssh-use/internal/paths"
)

func RunServers(args []string) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	op := args[0]
	if op == "list" {
		fs := flag.NewFlagSet("servers list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
			return 2
		}
		manager, err := loadManagerFn("agent")
		if err != nil {
			fmt.Fprintf(stderr, "ssh-use: %v\n", err)
			return 1
		}
		type entry struct {
			Name     string `json:"name"`
			Endpoint string `json:"endpoint"`
		}
		entries := make([]entry, 0, len(manager.Servers))
		for _, s := range manager.Servers {
			entries = append(entries, entry{s.Name(), s.Endpoint()})
		}
		if *asJSON {
			return writeJSON(entries)
		}
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tENDPOINT")
		for _, e := range entries {
			fmt.Fprintf(w, "%s\t%s\n", e.Name, e.Endpoint)
		}
		_ = w.Flush()
		return 0
	}
	if len(args) < 2 || (op != "add" && op != "remove") {
		fmt.Fprintln(stderr, "usage: ssh-use servers list | add <name> --agent <client.yaml> --admin <client.yaml> | remove <name>")
		return 2
	}
	name := args[1]
	fs := flag.NewFlagSet("servers "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "agent client bundle YAML")
	admin := fs.String("admin", "", "administrator client bundle YAML")
	local := fs.Bool("local", false, "managed local server")
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 {
		return 2
	}
	var spec *client.ServerConfig
	if op == "add" {
		spec = &client.ServerConfig{Local: *local}
		if *local && (*agent != "" || *admin != "") {
			fmt.Fprintln(stderr, "ssh-use: --local manages its own credentials")
			return 2
		}
		if !*local && *agent == "" && *admin == "" {
			fmt.Fprintln(stderr, "ssh-use: provide --agent or --admin client bundle")
			return 2
		}
		endpoint := ""
		for _, item := range []struct {
			value string
			dst   *string
		}{{*agent, &spec.Agent}, {*admin, &spec.Admin}} {
			if item.value == "" {
				continue
			}
			file, err := filepath.Abs(paths.ExpandHome(item.value))
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			cfg, err := gateway.LoadClient(file)
			if err != nil {
				fmt.Fprintf(stderr, "ssh-use: %v\n", err)
				return 1
			}
			if endpoint != "" && cfg.Endpoint != endpoint {
				fmt.Fprintln(stderr, "ssh-use: agent and admin bundles must address the same server")
				return 2
			}
			endpoint = cfg.Endpoint
			*item.dst = file
		}
	} else if fs.NFlag() != 0 {
		fmt.Fprintln(stderr, "ssh-use: remove takes only a server name")
		return 2
	}
	if err := client.Edit(name, spec); err != nil {
		fmt.Fprintf(stderr, "ssh-use: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s server: %s\n", op, name)
	return 0
}
