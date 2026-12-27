// serve runs the sample network for an app. It writes network.yaml to a folder,
// waits for the app's member.json, and answers with signed.json. Then it asks
// for one operation. It prints a line for each share that opened the secret.
//
//	serve <policy.yaml> <folder>
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/sample"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "serve <policy.yaml> <folder>")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := serve(ctx, os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve(ctx context.Context, document, folder string) error {
	policy, err := os.ReadFile(document)
	if err != nil {
		return err
	}
	network := sample.Start(ctx, filepath.Join(folder, "network"))
	defer network.Close()
	text, err := yaml.Marshal(network.Network)
	if err != nil {
		return err
	}
	if err := write(filepath.Join(folder, "network.yaml"), text); err != nil {
		return err
	}
	fmt.Println("waiting for member.json")
	member, err := wait(ctx, filepath.Join(folder, "member.json"))
	if err != nil {
		return err
	}
	if member.ID() != sample.Phone {
		return fmt.Errorf("the app is %s, and the sample needs %s", member.ID(), sample.Phone)
	}
	draft := network.Enrol(ctx, *member)
	network.Protect(ctx, policy)
	fmt.Println("asked", network.Request(ctx, "deploy", true))
	network.Observe(ctx)
	if text, err = json.Marshal(draft); err != nil {
		return err
	}
	if err := write(filepath.Join(folder, "signed.json"), text); err != nil {
		return err
	}
	for printed := 0; ; {
		for _, holder := range network.Opened()[printed:] {
			fmt.Println("opened with the share of", holder)
			printed++
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second / 4):
		}
	}
}

// write leaves no half-written file for the app to read.
func write(path string, data []byte) error {
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func wait(ctx context.Context, path string) (*vault.Member, error) {
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			var member vault.Member
			return &member, json.Unmarshal(data, &member)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second / 4):
		}
	}
}
