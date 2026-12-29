// found is everything around an app that begins a vault: the hub, the page that gives
// out the code, Apple, and a colleague who becomes an administrator. It works through
// files in a folder:
//
//	link.txt    the code to begin a vault
//	attest.txt  what the app wants vouched for, answered with device.json
//	invite.txt  the app's invite for bob, who uses only its three words
//	told.txt    is there once somebody read bob the words from the screen
//
// It prints what the page shows, and what bob sees.
//
//	found <folder>
package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/mobile"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/sample"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "found <folder>")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := found(ctx, os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func found(ctx context.Context, folder string) error {
	var h *hub.Hub
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer server.Close()
	err := os.MkdirAll(filepath.Join(folder, "hub"), 0o700)
	if err != nil {
		return err
	}
	if h, err = hub.New(ctx, hub.Options{Directory: filepath.Join(folder, "hub"), Key: keeper.NewLocal([32]byte{1}), Hosting: &hub.Hosting{URL: server.URL}, Client: &http.Client{Timeout: 10 * time.Second}, Interval: 200 * time.Millisecond}); err != nil {
		return err
	}
	running, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); h.Run(running) }()
	defer func() { stop(); <-done; _ = h.Close() }()

	ticket, err := h.Reserve(ctx, "user-1", "acme", ledger.Test)
	if err != nil {
		return err
	}
	if err := write(filepath.Join(folder, "link.txt"), []byte(server.URL+"/start#"+ticket.Ticket)); err != nil {
		return err
	}
	if err := vouch(ctx, folder); err != nil {
		return err
	}
	for {
		vaults, err := h.Vaults(ctx, "user-1")
		if err != nil {
			return err
		}
		if len(vaults) == 1 && vaults[0].State == hub.Begun {
			fmt.Println("the page shows", vaults[0].Mark)
			break
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	return administer(ctx, folder, server.URL)
}

// vouch is Apple, for a simulator that has no App Attest.
func vouch(ctx context.Context, folder string) error {
	text, err := wait(ctx, filepath.Join(folder, "attest.txt"))
	if err != nil {
		return err
	}
	hash, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil {
		return err
	}
	apple, err := authority.New("apple")
	if err != nil {
		return err
	}
	object, err := apple.Apple(authority.App{ID: sample.AppID, ClientDataHash: hash, Category: 3, At: time.Now()})
	if err != nil {
		return err
	}
	root := string(apple.PEM())
	answer, err := json.Marshal(map[string]any{
		"device":   vault.Device{Platform: vault.Simulated, AppID: sample.AppID, Attestation: object},
		"emulated": vault.Emulated{Nitro: root, Apple: root, Web: root},
	})
	if err != nil {
		return err
	}
	return write(filepath.Join(folder, "device.json"), answer)
}

// administer is bob, with a phone of his own.
func administer(ctx context.Context, folder, address string) error {
	if _, err := wait(ctx, filepath.Join(folder, "told.txt")); err != nil {
		return err
	}
	text, err := wait(ctx, filepath.Join(folder, "invite.txt"))
	if err != nil {
		return err
	}
	_, words, err := join.ParseLink(string(text))
	if err != nil {
		return err
	}
	bob, err := newPhone(filepath.Join(folder, "bob"))
	if err != nil {
		return err
	}
	var met mobile.Met
	for {
		err := bob.ask(ctx, mobile.Request{Op: "meet", Hub: address, Organization: "acme", Words: words.String()}, &met)
		if err == nil {
			break
		}
		// The app shows the words a moment before they can be used.
		if !strings.Contains(err.Error(), "there is no invite with that first word") {
			return err
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	fmt.Println("met as", met.Administrator)
	bob.identity.Administrator, bob.identity.Hub = met.Administrator, met.Hub
	for joined := (mobile.Joining{}); !joined.Joined; {
		if err := bob.ask(ctx, mobile.Request{Op: "joined"}, &joined); err != nil {
			return err
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	fmt.Println("administers")
	for {
		err := bob.ask(ctx, mobile.Request{Op: "administrators"}, nil)
		if err != nil && strings.Contains(err.Error(), "nobody knows acme/bob") {
			fmt.Println("removed")
			// The app still reads the ledger here.
			<-ctx.Done()
			return nil
		}
		if err != nil {
			return err
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
}

// phone only administers, with keys in memory.
type phone struct {
	identity    mobile.Identity
	admin, read *ecdsa.PrivateKey
}

func newPhone(directory string) (*phone, error) {
	p := &phone{identity: mobile.Identity{Network: filepath.Join(directory, "network.yaml"), Directory: directory}}
	for _, made := range []struct {
		key   **ecdsa.PrivateKey
		point *[]byte
	}{{&p.admin, &p.identity.AdminKey}, {&p.read, &p.identity.ReadKey}} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		*made.key = key
		if *made.point, err = vault.Point(key.Public()); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *phone) ask(ctx context.Context, r mobile.Request, into any) error {
	r.Identity = p.identity
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var answer struct {
		Value json.RawMessage `json:"value"`
		Error string          `json:"error"`
	}
	if err := json.Unmarshal(mobile.Do(ctx, text, func(key mobile.Key, in []byte) ([]byte, error) {
		if key == mobile.ReadKey {
			return p.read.Sign(rand.Reader, in, crypto.SHA256)
		}
		return p.admin.Sign(rand.Reader, in, crypto.SHA256)
	}), &answer); err != nil {
		return err
	}
	if answer.Error != "" {
		return errors.New(answer.Error)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(answer.Value, into)
}

// write leaves no half-written file for the app to read.
func write(path string, data []byte) error {
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func wait(ctx context.Context, path string) ([]byte, error) {
	for {
		data, err := os.ReadFile(path)
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
	}
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second / 4):
		return nil
	}
}
