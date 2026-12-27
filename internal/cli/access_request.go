package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
)

// asked is what somebody asks for, the same for each of the roles.
type asked struct {
	reason   string
	duration time.Duration
	access   credential.Access
}

func (a accessSignIn) request() *cobra.Command {
	var want asked
	var mode string
	cmd := &cobra.Command{
		Use: "request <role>...", Short: "Ask for roles, and wait for approval if they need it", Args: cobra.MinimumNArgs(1),
		Long: "Ask for roles, and wait for approval if they need it. Each role is a grant of its own, with the same reason, duration and access.\n\n" +
			"Nothing is asked for unless each role is one that you can have in that way and for that long. After that, one that is refused does not end the others.",
		Example: "  telltale access request inspect-orders --duration 20m --reason \"Trace order 1042\"\n  telltale access request inspect-orders inventory-cli --duration 1h --reason \"OPS-417\"",
		RunE: func(cmd *cobra.Command, args []string) error {
			if want.duration < time.Minute || want.duration%time.Minute != 0 {
				return fmt.Errorf("--duration must be in whole minutes, such as 20m, not %s", want.duration)
			}
			want.access = credential.Access(mode)
			client, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			offered, err := client.Roles(cmd.Context())
			if err != nil {
				return err
			}
			roles, err := want.of(offered, args)
			if err != nil {
				return err
			}
			grants, failed := a.ask(cmd, client, roles, want)
			if len(grants) > 0 {
				if err := printGrants(cmd, grants); err != nil {
					return errors.Join(failed, err)
				}
			}
			if failed != nil && len(grants) > 0 {
				names := make([]string, len(grants))
				for i, grant := range grants {
					names[i] = "telltale access revoke " + grant.ID
				}
				return fmt.Errorf("%w\nyou have the others, and can give them back: %s", failed, strings.Join(names, "; "))
			}
			return failed
		},
	}
	cmd.Flags().DurationVar(&want.duration, "duration", 0, "How long you need each, up to the role's maxDuration")
	cmd.Flags().StringVar(&want.reason, "reason", "", "Why you need them (required unless approval is auto)")
	cmd.Flags().StringVar(&mode, "access", "", "How they reach your tools: remote-proxy, local-proxy, install or install-auto (default: each role's first that gives you something to use)")
	if err := cmd.MarkFlagRequired("duration"); err != nil {
		panic(err)
	}
	return cmd
}

// of finds the roles of names, or says what is wrong with each.
func (w asked) of(offered []access.Explanation, names []string) ([]access.Explanation, error) {
	var roles []access.Explanation
	var errs []error
	for i, name := range names {
		if slices.Contains(names[:i], name) {
			errs = append(errs, fmt.Errorf("the role %s is there twice", name))
			continue
		}
		at := slices.IndexFunc(offered, func(role access.Explanation) bool { return role.Role == name })
		if at < 0 {
			errs = append(errs, fmt.Errorf("there is no role %q for you; `telltale access list` shows those you can have", name))
			continue
		}
		role := offered[at]
		if w.access != "" && !slices.Contains(strings.Split(role.Access, ", "), string(w.access)) {
			errs = append(errs, fmt.Errorf("the role %s cannot be had by access %s: it has %s", name, w.access, role.Access))
		}
		if longest, err := time.ParseDuration(role.MaxDuration); err == nil && w.duration > longest {
			errs = append(errs, fmt.Errorf("the role %s can last up to %s, not %s", name, role.MaxDuration, w.duration))
		}
		roles = append(roles, role)
	}
	return roles, errors.Join(errs...)
}

// ask requests each role, and then waits for those that somebody has to agree to.
func (a accessSignIn) ask(cmd *cobra.Command, client *api.Client, roles []access.Explanation, want asked) (grants []api.Grant, err error) {
	var requested []api.Grant
	var errs []error
	fail := func(role string, err error) {
		if len(roles) > 1 {
			err = fmt.Errorf("role %s: %w", role, err)
		}
		errs = append(errs, err)
	}
	for _, role := range roles {
		wish := api.Wish{Policy: role.Policy, Role: role.Role, Reason: want.reason, Minutes: int64(want.duration / time.Minute), Access: want.access}
		if wish.Access == "" && len(role.Opens) > 0 {
			wish.Access = role.Opens[0]
		}
		grant, err := client.Request(cmd.Context(), wish)
		if err != nil {
			fail(role.Role, err)
			continue
		}
		requested = append(requested, grant)
		if err := warnUnopened(cmd.ErrOrStderr(), role, grant); err != nil {
			fail(role.Role, err)
		}
	}
	for _, grant := range requested {
		granted, err := a.wait(cmd, client, grant)
		if err != nil {
			fail(grant.Role, err)
			continue
		}
		grants = append(grants, granted)
	}
	return grants, errors.Join(errs...)
}

// warnUnopened says so where a grant opens nothing by itself.
func warnUnopened(notes io.Writer, role access.Explanation, grant api.Grant) error {
	var why string
	switch {
	case opens(grant):
		return nil
	case grant.Access == "":
		why = "the broker does not change your own account yet"
	case len(role.Opens) > 0:
		why = fmt.Sprintf("%s is not available yet. Ask with --access %s instead", grant.Access, role.Opens[0])
	case strings.Contains(role.Access, string(credential.Install)):
		why = fmt.Sprintf("the broker makes no credential for %s yet", role.Target)
	default:
		why = fmt.Sprintf("%s is not available yet, and the role does not allow install", grant.Access)
	}
	_, err := fmt.Fprintf(notes, "Warning: this grant of %s opens nothing by itself: %s\n", grant.Role, why)
	return err
}
