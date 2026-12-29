// telltale-vault-ios is pkg/vault/mobile as a C library, for the iPhone app in
// clients/apple/iphone. Its build-core.sh builds it.
package main

/*
#include <stdint.h>
#include <stdlib.h>

// telltale_use has the app use a key of mobile.Key: 0 to sign, 1 to open its share, 2 to
// read, 3 to let that key read for an hour, 4 to administer, or 5 to let the key that reads do so for an administrator. It writes to out and gives how many bytes. When it can't, it writes why, and
// gives how many bytes that has, less than 0.
typedef int32_t (*telltale_use)(uintptr_t context, int32_t key, const uint8_t *in, int32_t size, uint8_t *out, int32_t capacity);

static inline int32_t telltale_call_use(telltale_use use, uintptr_t context, int32_t key, const uint8_t *in, int32_t size, uint8_t *out, int32_t capacity) {
	return use(context, key, in, size, out, capacity);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/flanksource/telltale/pkg/vault/mobile"
)

// running are the requests that did not end, by the app's own number.
var running sync.Map

// TelltaleCancel stops the request that has this number, which then ends with an error.
// It gives 0 if there is none, such as one that did not start yet.
//
//export TelltaleCancel
func TelltaleCancel(app C.uintptr_t) C.int32_t {
	stop, found := running.Load(app)
	if !found {
		return 0
	}
	stop.(context.CancelFunc)()
	return 1
}

// TelltaleCall is mobile.Do. The caller gives its answer to TelltaleFree.
//
//export TelltaleCall
func TelltaleCall(request *C.char, use C.telltale_use, app C.uintptr_t) *C.char {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	running.Store(app, stop)
	defer running.Delete(app)
	return C.CString(string(mobile.Do(ctx, []byte(C.GoString(request)), func(key mobile.Key, in []byte) ([]byte, error) {
		if len(in) == 0 {
			return nil, errors.New("there is nothing to use a key on")
		}
		out := make([]byte, 1024)
		n := int(C.telltale_call_use(use, app, C.int32_t(key), (*C.uint8_t)(unsafe.Pointer(&in[0])), C.int32_t(len(in)), (*C.uint8_t)(unsafe.Pointer(&out[0])), C.int32_t(len(out))))
		if n == 0 || max(n, -n) > len(out) {
			return nil, fmt.Errorf("the app gave %d bytes for a key", n)
		}
		if n < 0 {
			return nil, errors.New(string(out[:-n]))
		}
		return out[:n], nil
	})))
}

// TelltaleFree frees an answer.
//
//export TelltaleFree
func TelltaleFree(answer *C.char) { C.free(unsafe.Pointer(answer)) }

func main() {}
