package cli

import (
	"errors"
	"fmt"
	"runtime"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/terminalui"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/service"
)

const fingersWarning = "Adding or removing a fingerprint on this Mac ends keys in the Secure Enclave for good, so have a second administrator before you rely on them."

func inFlag(cmd *cobra.Command, in *string) {
	cmd.Flags().StringVar(in, "in", "", "Where your keys are kept: enclave, for this Mac's Secure Enclave with Touch ID, or keychain. A terminal asks")
}

// givenPlace is what a flag says, or empty.
func givenPlace(in string) (service.Place, error) {
	switch place := service.Place(in); place {
	case "", service.InEnclave, service.InKeychain:
		return place, nil
	}
	if in == inAWSKMS || in == inGCPKMS {
		return "", fmt.Errorf("--in %s is for a service or job, with telltale vault keys: a person's keys are kept in enclave or keychain", in)
	}
	return "", fmt.Errorf("--in %s: a person's keys are kept in enclave or keychain", in)
}

func readPlace(in string) (service.Place, error) {
	place, err := givenPlace(in)
	if err == nil && place == "" {
		err = errors.New("say where your keys are kept, with --in enclave or --in keychain")
	}
	return place, err
}

// place is where this computer can keep a person's keys.
type place struct {
	in    service.Place
	label string
}

// offerPlaces are those that work here, and says why another does not. Only one of them
// is there if a flag said so.
func (q *questions) offerPlaces(only service.Place) ([]place, error) {
	var places []place
	var problems error
	if only != service.InKeychain {
		if err := enclave.Check(enclave.Person); err == nil {
			places = append(places, place{service.InEnclave, "in this Mac's Secure Enclave, with Touch ID (recommended)"})
		} else if !errors.Is(err, &enclave.Error{Code: enclave.NotMac}) || only != "" {
			problems = fmt.Errorf("the Secure Enclave can't be used: %w", err)
		}
	}
	if only != service.InEnclave {
		label := "in the keychain of this computer"
		if runtime.GOOS == "darwin" {
			label = "in the macOS keychain, without Touch ID"
		}
		if err := keychain.Check(); err == nil {
			places = append(places, place{service.InKeychain, label})
		} else {
			problems = errors.Join(problems, err)
		}
	}
	if len(places) == 0 {
		return nil, problems
	}
	if problems != nil {
		q.say(terminalui.Muted.Render(problems.Error()+"."), "")
	}
	return places, nil
}

// sayPlaces says what each place means. Plain questions show no descriptions, so this
// is not one.
func (q *questions) sayPlaces(places []place) {
	for _, place := range places {
		switch place.in {
		case service.InEnclave:
			q.say(terminalui.Muted.Render(fingersWarning))
		case service.InKeychain:
			q.say(terminalui.Muted.Render("Any program that runs as you can read a key in the keychain."))
		}
	}
	q.say("")
}

// askPlace asks where new keys are kept, unless a flag said it.
func (q *questions) askPlace(cmd *cobra.Command, in string) error {
	if in != "" || cmd.Flags().Changed("in") {
		return nil
	}
	if from := cmd.Flags().Lookup("from"); from != nil && from.Changed {
		return q.set(cmd, "in", string(service.InKeychain))
	}
	places, err := q.offerPlaces("")
	if err != nil {
		return err
	}
	q.sayPlaces(places)
	var options []huh.Option[service.Place]
	for _, place := range places {
		options = append(options, huh.NewOption(place.label, place.in))
	}
	where := places[0].in
	if err := choose(cmd.Context(), q, "Where are your keys kept?", "", &where, options...); err != nil {
		return err
	}
	return q.set(cmd, "in", string(where))
}
