// Package ministack runs the MiniStack emulator of AWS for tests, with the
// Docker engine that the docker command uses.
package ministack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Image is MiniStack 1.6.1.
const Image = "ministackorg/ministack@sha256:6399e034469c01f0fe18149a79f0de2129dc1b2a40f59d42462ae2b85b2416f0"

// Instance is one that runs.
type Instance struct {
	URL       string
	container string
	tunnel    *exec.Cmd
}

// Start runs one, and waits until it answers. It listens only on the Docker
// host's loopback interface. If that host is another machine, a tunnel leads to
// it.
func Start(ctx context.Context) (_ *Instance, err error) {
	id, err := docker(ctx, "run", "--detach", "--rm", "--publish", "127.0.0.1::4566", "--env", "CLOUDTRAIL_RECORDING=1", "--env", "CLOUDTRAIL_MAX_EVENTS=200000", Image)
	if err != nil {
		return nil, err
	}
	i := &Instance{container: id}
	defer func() {
		if err != nil {
			err = errors.Join(err, i.Stop())
		}
	}()
	address, err := docker(ctx, "port", id, "4566/tcp")
	if err != nil {
		return nil, err
	}
	endpoint, err := docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return nil, err
	}
	if remote, isRemote := strings.CutPrefix(endpoint, "ssh://"); isRemote {
		if address, err = i.forward(remote, address); err != nil {
			return nil, err
		}
	}
	i.URL = "http://" + address
	return i, i.wait(ctx)
}

func docker(ctx context.Context, args ...string) (string, error) {
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, "docker", args...)
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, bytes.TrimSpace(stderr.Bytes()))
	}
	return strings.TrimSpace(string(output)), nil
}

func (i *Instance) forward(remote, address string) (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	local := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return "", err
	}
	i.tunnel = exec.Command("ssh", "-N", "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes", "-L", local+":"+address, remote)
	return local, i.tunnel.Start()
}

func (i *Instance) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, i.URL+"/_ministack/health", nil)
		if err != nil {
			return err
		}
		response, err := http.DefaultClient.Do(request)
		if err == nil {
			err = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("MiniStack did not start at %s: %w", i.URL, errors.Join(ctx.Err(), err))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Stop ends the container, which removes itself, and the tunnel.
func (i *Instance) Stop() error {
	_, err := docker(context.Background(), "stop", "--time", "1", i.container)
	if i.tunnel != nil && i.tunnel.Process != nil {
		err = errors.Join(err, i.tunnel.Process.Kill())
		// It was killed, which is what Wait reports.
		_ = i.tunnel.Wait()
	}
	return err
}
