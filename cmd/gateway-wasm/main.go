//go:build wasip1

// Command gateway-wasm judges requests for the policy checker in gateway/, as a
// WebAssembly library. The checker copies JSON into memory it gets from alloc, passes its
// address and size, and is returned address<<32|size of a JSON answer. It
// releases both.
package main

import (
	"encoding/json"
	"errors"
	"unsafe"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func main() {}

var (
	// pinned keeps memory the checker holds an address of from being collected.
	pinned   = map[uint32][]byte{}
	policies *cedar.Policies
)

type question struct {
	Account string             `json:"account"`
	Request cloudflare.Request `json:"request"`
	Claims  map[string]string  `json:"claims"`
	// Databases are the names of D1 databases, by ID.
	Databases map[string]string `json:"databases"`
}

type answer struct {
	Error string `json:"error,omitempty"`
	// Unknown is why a request could not be judged, which refuses it.
	Unknown string             `json:"unknown,omitempty"`
	Access  *cloudflare.Access `json:"access,omitempty"`
	// Details are for the checker alone. The gateway does not show them.
	Details  *cloudflare.Details `json:"details,omitempty"`
	Decision cedar.Decision      `json:"decision"`
}

//go:wasmexport alloc
func alloc(size uint32) uint32 {
	memory := make([]byte, max(size, 1))
	address := uint32(uintptr(unsafe.Pointer(&memory[0])))
	pinned[address] = memory
	return address
}

//go:wasmexport release
func release(address uint32) { delete(pinned, address) }

//go:wasmexport load
func load(address, size uint32) uint64 {
	loaded, err := cedar.Load("policy.cedar", pinned[address][:size])
	if err != nil {
		return reply(answer{Error: err.Error()})
	}
	if err := loaded.RequireActions(); err != nil {
		return reply(answer{Error: err.Error()})
	}
	policies = loaded
	return reply(answer{})
}

//go:wasmexport decide
func decide(address, size uint32) uint64 {
	asked, err := read(address, size)
	if err != nil {
		return reply(answer{Error: err.Error()})
	}
	access, err := cloudflare.Decode(asked.Account, asked.Request)
	if err != nil {
		return reply(answer{Unknown: err.Error()})
	}
	for _, id := range access.DatabaseIDs() {
		if name := asked.Databases[id]; name != "" {
			if access.Databases == nil {
				access.Databases = map[string]string{}
			}
			access.Databases[id] = name
		}
	}
	caller := &identity.Caller{Provider: "github", Subject: asked.Claims["sub"], Claims: map[string]any{}}
	for name, value := range asked.Claims {
		caller.Claims[name] = value
	}
	decision, err := policies.Authorize(caller, access)
	if err != nil {
		return reply(answer{Error: err.Error()})
	}
	return reply(answer{Access: &access, Details: access.Details, Decision: decision})
}

func read(address, size uint32) (question, error) {
	var asked question
	if policies == nil {
		return asked, errors.New("no policies are loaded")
	}
	err := json.Unmarshal(pinned[address][:size], &asked)
	return asked, err
}

func reply(given answer) uint64 {
	encoded, err := json.Marshal(given)
	if err != nil {
		panic(err)
	}
	address := alloc(uint32(len(encoded)))
	copy(pinned[address], encoded)
	return uint64(address)<<32 | uint64(len(encoded))
}
