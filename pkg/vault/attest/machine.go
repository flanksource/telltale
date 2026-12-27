package attest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Claims are what a machine has the hypervisor sign with its measurements.
type Claims struct {
	// PublicKey is an RSA key as SubjectPublicKeyInfo, which KMS encrypts to.
	PublicKey []byte
	UserData  []byte
	Nonce     []byte
}

// Machine gets documents of the machine that this runs on.
type Machine interface {
	Attest(ctx context.Context, claims Claims) ([]byte, error)
}

// Command is AWS's nitro-tpm-attest, or a program with the same arguments.
type Command string

// NitroTPM is the program of Amazon Linux's aws-nitro-tpm-tools.
const NitroTPM Command = "/usr/bin/nitro-tpm-attest"

func (c Command) Attest(ctx context.Context, claims Claims) (document []byte, err error) {
	directory, err := os.MkdirTemp("", "telltale-vault-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(directory)) }()
	var args []string
	for _, claim := range []struct {
		name  string
		value []byte
	}{{"public-key", claims.PublicKey}, {"user-data", claims.UserData}, {"nonce", claims.Nonce}} {
		if len(claim.value) == 0 {
			continue
		}
		path := filepath.Join(directory, claim.name)
		if err := os.WriteFile(path, claim.value, 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--"+claim.name, path)
	}
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, string(c), args...)
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", c, err, bytes.TrimSpace(stderr.Bytes()))
	}
	return stdout.Bytes(), nil
}
