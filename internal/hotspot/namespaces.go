package hotspot

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// reachableFunc refuses a process that is apart from this one in any of the
// kinds of namespace, such as net, which one in a container is.
type reachableFunc func(pid int, kinds ...string) error

// sameNamespaces is nil when the proc filesystem at root says pid is in this
// process's namespaces of kinds. One it does not say is a refusal too.
func sameNamespaces(root string, pid int, kinds ...string) error {
	for _, kind := range kinds {
		ours, err := os.Readlink(filepath.Join(root, "self", "ns", kind))
		if err != nil {
			return fmt.Errorf("read the %s namespace of telltale: %w", kind, err)
		}
		theirs, err := os.Readlink(filepath.Join(root, strconv.Itoa(pid), "ns", kind))
		if err != nil {
			return fmt.Errorf("read the %s namespace of process %d, to tell whether it is in a container: %w", kind, pid, err)
		}
		if ours != theirs {
			return fmt.Errorf("process %d is in another %s namespace (%s, telltale is in %s), as in a container: run telltale in it", pid, kind, theirs, ours)
		}
	}
	return nil
}
