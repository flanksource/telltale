package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
)

// whoseFlags are those that an administrator says whose grants with. The function
// reads them, and is false where there are none.
func whoseFlags(cmd *cobra.Command) func() (broker.Whose, bool, error) {
	var whose broker.Whose
	cmd.Flags().StringVar(&whose.Person, "person", "", "For administrators: a person's, by email or subject, on every device")
	cmd.Flags().StringVar(&whose.Device, "device", "", "For administrators: a device's, by its ID from `status --person`; with --person, only that person's there")
	return func() (broker.Whose, bool, error) {
		person, device := cmd.Flags().Changed("person"), cmd.Flags().Changed("device")
		if person && whose.Person == "" || device && whose.Device == "" {
			return whose, false, errors.New("--person and --device need a value")
		}
		return whose, person || device, nil
	}
}

func (a accessSignIn) status() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use: "status", Short: "Show your grants and requests, and when each ends", Args: cobra.NoArgs,
		Long: "Show your grants and requests, and when each ends. An administrator of the policies can see those of a person, of a device or of everybody.",
	}
	whose := whoseFlags(cmd)
	cmd.Flags().BoolVar(&all, "all", false, "For administrators: everybody's")
	cmd.MarkFlagsMutuallyExclusive("all", "person")
	cmd.MarkFlagsMutuallyExclusive("all", "device")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		others, some, err := whose()
		if err != nil {
			return err
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		if !all && !some {
			grants, err := client.Grants(cmd.Context())
			if err != nil {
				return err
			}
			return printGrants(cmd, grants)
		}
		held, err := client.Everybodys(cmd.Context(), others)
		if err != nil {
			return err
		}
		for i := range held {
			held[i].Ends = held[i].Ends.Local()
		}
		return printRecords(cmd, held)
	}
	return cmd
}

func (a accessSignIn) revoke() *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use: "revoke [role]", Short: "End your grants and requests of a role early", Args: cobra.MaximumNArgs(1),
		Long: "End your grants and requests of a role early. Give the ID of one to end only that.\n\n" +
			"An administrator of the policies can end anybody's grant with --grant, and with --person or --device all that a person or a device has. Those also end the sign-ins, so that no new token or credential comes from them. A credential that was given out before lasts up to 15 minutes more.",
		Example: "  telltale access revoke inspect-orders\n  telltale access revoke --person ada@example.com",
	}
	whose := whoseFlags(cmd)
	cmd.Flags().StringVar(&id, "grant", "", "One grant or request by its ID, for administrators also of somebody else")
	cmd.MarkFlagsMutuallyExclusive("grant", "person")
	cmd.MarkFlagsMutuallyExclusive("grant", "device")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		others, some, err := whose()
		if err != nil {
			return err
		}
		if (len(args) == 1) == (some || id != "") {
			return errors.New("say what to end with one of these: a role, --grant, or --person and --device")
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		switch {
		case some:
			return revokeAll(cmd.Context(), cmd.ErrOrStderr(), client, others)
		case id != "":
			if err := client.Revoke(cmd.Context(), id); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.ErrOrStderr(), "Ended %s\n", id)
			return err
		}
		return revokeOwn(cmd.Context(), cmd.ErrOrStderr(), client, args[0])
	}
	return cmd
}

func revokeAll(ctx context.Context, notes io.Writer, client *api.Client, whose broker.Whose) error {
	ended, err := client.RevokeAll(ctx, whose)
	if err != nil {
		return err
	}
	for _, grant := range ended.Grants {
		if _, err := fmt.Fprintf(notes, "Ended %s of %s (%s)\n", grant.Role, grant.Person, grant.ID); err != nil {
			return err
		}
	}
	if len(ended.Grants) == 0 && ended.SignIns == 0 {
		return errors.New("nobody was signed in and nothing was granted there: check the person or the device; `telltale access status --all --json` has the whole IDs")
	}
	_, err = fmt.Fprintf(notes, "Ended %d grants and requests, and %d sign-ins\n", len(ended.Grants), ended.SignIns)
	return err
}

// revokeOwn ends the caller's own of a role, or the one with an ID.
func revokeOwn(ctx context.Context, notes io.Writer, client *api.Client, named string) error {
	grants, err := client.Grants(ctx)
	if err != nil {
		return err
	}
	ending := slices.DeleteFunc(grants, func(grant api.Grant) bool { return grant.ID != named && grant.Role != named })
	if len(ending) == 0 {
		return fmt.Errorf("you have no grant or request of %q; `telltale access status` shows those you have", named)
	}
	// One that fails must not keep the others.
	var failed []error
	for _, grant := range ending {
		if err := client.Revoke(ctx, grant.ID); err != nil {
			failed = append(failed, fmt.Errorf("%s (%s) goes on: %w", grant.Role, grant.ID, err))
			continue
		}
		if _, err := fmt.Fprintf(notes, "Ended %s (%s)\n", grant.Role, grant.ID); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
