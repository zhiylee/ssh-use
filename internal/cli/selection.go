package cli

import (
	"fmt"
	"strings"

	"github.com/zhiylee/ssh-use/internal/client"
)

var loadManagerFn = client.Load

// Only parse client flags before the command separator. Remote command arguments
// and filenames after -- are never interpreted as routing options.
func serverArgs(args []string) ([]string, string, error) {
	var rest []string
	name := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if arg != "--server" && !strings.HasPrefix(arg, "--server=") {
			rest = append(rest, arg)
			continue
		}
		if name != "" {
			return nil, "", fmt.Errorf("--server may only be specified once")
		}
		if arg == "--server" {
			i++
			if i >= len(args) {
				return nil, "", fmt.Errorf("--server requires a name")
			}
			name = args[i]
		} else {
			name = strings.TrimPrefix(arg, "--server=")
		}
		if name == "" || strings.HasPrefix(name, "-") {
			return nil, "", fmt.Errorf("--server requires a name")
		}
	}
	return rest, name, nil
}
