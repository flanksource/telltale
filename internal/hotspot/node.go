package hotspot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
	"github.com/gorilla/websocket"
)

const nodeCaveat = "Samples by the clock of the main thread with its idle time left out, not CPU time. Worker threads are not in them, and a function V8 inlined counts as its caller."

// inspectorSource profiles a Node.js process with V8's own CPU profiler, over
// the debugger port SIGUSR1 has Node.js open.
// reachable refuses a process whose debugger this one could not reach, and so
// not close, before it is sent the signal.
func inspectorSource(attach bool, reachable reachableFunc) Source {
	return Source{Name: "inspector", Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (reading Reading, err error) {
		if !attach {
			return Reading{}, needsAttach("name the JavaScript functions", fmt.Sprintf("it sends SIGUSR1, which opens Node.js's debugger on 127.0.0.1:%d, where any local program can run code in the process until the profile ends, and has it print so on its stderr", inspectorPort))
		}
		if err := reachable(pid, "net", "pid"); err != nil {
			return Reading{}, fmt.Errorf("its debugger would open out of reach, and could not be closed: %w", err)
		}
		debugger, err := openInspector(ctx, pid)
		if err != nil {
			return Reading{}, err
		}
		defer func() { err = errors.Join(err, debugger.close(ctx)) }()
		profile, err := debugger.profile(ctx, seconds)
		if err != nil {
			return Reading{}, err
		}
		return nodeReading(profile)
	}}
}

// inspector is a connection to the debugger of a Node.js process.
type inspector struct {
	pid, port int
	// opened is a debugger that was closed before, and is closed again.
	opened bool
	// foreign is a session that turned out to be of another process, which
	// is never told to close its debugger.
	foreign bool
	conn    *websocket.Conn
	last    int
}

// openInspector connects to pid's debugger, opening it when it is closed. An
// error after it was opened closes it, or says that it may be open.
func openInspector(ctx context.Context, pid int) (*inspector, error) {
	configured, err := nodeDebugger(ctx, pid)
	if err != nil {
		return nil, err
	}
	before, err := clickyprocess.ListeningPorts(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("find the debugger of process %d: %w", pid, err)
	}
	debugger := &inspector{pid: pid, port: configured.port}
	if !slices.Contains(before, configured.port) {
		if configured.started && configured.port == 0 {
			return nil, fmt.Errorf("process %d was started with its debugger on a port of its own choosing (--inspect=0), which SIGUSR1 does not reopen and telltale cannot tell from its other ports %v", pid, before)
		}
		if err := signalInspector(pid); err != nil {
			return nil, err
		}
		debugger.opened = true
		if err := debugger.await(ctx, before); err != nil {
			return nil, errors.Join(err, debugger.leftOpen())
		}
	}
	if err := debugger.connect(); err != nil {
		return nil, errors.Join(err, debugger.close(ctx))
	}
	return debugger, nil
}

// signalInspector has pid open its debugger. SIGUSR1 ends a process that does
// not handle it, as Node.js started with --disable-sigusr1 does not, so it is
// sent only to one that does.
func signalInspector(pid int) error {
	caught, err := catches(pid, syscall.Signal(sigUSR1))
	if err != nil {
		return fmt.Errorf("find whether process %d handles SIGUSR1: %w", pid, err)
	}
	if !caught {
		return fmt.Errorf("process %d does not handle SIGUSR1, which would end it: Node.js was started with --disable-sigusr1, or is still starting", pid)
	}
	if err := syscall.Kill(pid, syscall.Signal(sigUSR1)); err != nil {
		return fmt.Errorf("send SIGUSR1 to process %d: %w", pid, err)
	}
	return nil
}

// await finds the port the process listens on now and did not before.
func (i *inspector) await(ctx context.Context, before []int) error {
	// The signal is sent: what it opened is waited for, and closed, whatever
	// ends the command meanwhile.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for {
		ports, err := clickyprocess.ListeningPorts(ctx, i.pid)
		if err != nil {
			return fmt.Errorf("find the debugger of process %d: %w", i.pid, err)
		}
		for _, port := range ports {
			if !slices.Contains(before, port) {
				i.port = port
				return nil
			}
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			return fmt.Errorf("process %d opened no debugger within 5s of SIGUSR1: another program may have port %d, or its own code opened the debugger already, on one of its ports %v", i.pid, i.port, before)
		}
	}
}

// connect joins the debugger's session, and checks it is of the process.
func (i *inspector) connect() error {
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", i.port))
	if err != nil {
		return fmt.Errorf("list the debugger's sessions: %w", err)
	}
	// The body is read whole below; a failed close after that loses nothing.
	defer func() { _ = response.Body.Close() }()
	var targets []struct {
		URL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(response.Body).Decode(&targets); err != nil {
		return fmt.Errorf("port %d of process %d is not a Node.js debugger: %w", i.port, i.pid, err)
	}
	if len(targets) != 1 || !strings.HasPrefix(targets[0].URL, "ws://") {
		return fmt.Errorf("the debugger on port %d offers %d sessions, want 1", i.port, len(targets))
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, handshake, err := dialer.Dial(targets[0].URL, nil)
	if err != nil {
		return fmt.Errorf("connect to the debugger: %w", err)
	}
	_ = handshake.Body.Close() // gorilla has read all there is of it
	i.conn = conn
	var pid int
	if err := i.evaluate("process.pid", &pid); err != nil {
		return err
	}
	if pid != i.pid {
		i.foreign = true
		return fmt.Errorf("the debugger on port %d is of process %d, not %d", i.port, pid, i.pid)
	}
	return nil
}

// call runs one method of the DevTools protocol and decodes its result.
func (i *inspector) call(method string, params map[string]any, into any) error {
	i.last++
	deadline := time.Now().Add(stopTime)
	if err := errors.Join(i.conn.SetWriteDeadline(deadline), i.conn.SetReadDeadline(deadline)); err != nil {
		return err
	}
	if err := i.conn.WriteJSON(map[string]any{"id": i.last, "method": method, "params": params}); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	for {
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := i.conn.ReadJSON(&reply); err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		switch {
		case reply.ID != i.last: // an event, or a reply nobody waits for
		case reply.Error != nil:
			return fmt.Errorf("%s: %s", method, reply.Error.Message)
		case into == nil:
			return nil
		default:
			return json.Unmarshal(reply.Result, into)
		}
	}
}

// evaluate runs a JavaScript expression in the process.
func (i *inspector) evaluate(expression string, into any) error {
	var evaluated struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if err := i.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &evaluated); err != nil {
		return err
	}
	if evaluated.Exception != nil {
		return fmt.Errorf("evaluate %s: %s", expression, evaluated.Exception)
	}
	return json.Unmarshal(evaluated.Result.Value, into)
}

// profile runs V8's CPU profiler for seconds.
func (i *inspector) profile(ctx context.Context, seconds int) (profile cpuProfile, err error) {
	if err := i.call("Profiler.enable", nil, nil); err != nil {
		return cpuProfile{}, err
	}
	if err := i.call("Profiler.start", nil, nil); err != nil {
		return cpuProfile{}, err
	}
	waited := pause(ctx, time.Duration(seconds)*time.Second)
	var stopped struct {
		Profile cpuProfile `json:"profile"`
	}
	err = errors.Join(waited, i.call("Profiler.stop", nil, &stopped), i.call("Profiler.disable", nil, nil))
	return stopped.Profile, err
}

// close leaves the session and closes the debugger, if it was opened here.
func (i *inspector) close(ctx context.Context) error {
	if i.conn == nil {
		return i.leftOpen()
	}
	if !i.opened {
		return i.conn.Close()
	}
	if i.foreign {
		_ = i.conn.Close()
		return i.leftOpen()
	}
	// process._debugEnd ends the debugger, this session with it, without
	// waiting for the event loop, which a busy process may never return to.
	// Its reply is lost with the session. The process checks that it is the
	// one meant, as a session may fail before it said whose it is.
	_ = i.evaluate(fmt.Sprintf("process.pid === %d && process._debugEnd()", i.pid), new(any))
	_ = i.conn.Close()
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for {
		ports, err := clickyprocess.ListeningPorts(closing, i.pid)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if err == nil && !slices.Contains(ports, i.port) {
			return nil
		}
		if err := pause(closing, 50*time.Millisecond); err != nil {
			return i.leftOpen()
		}
	}
}

// leftOpen says that a debugger opened here may still be.
func (i *inspector) leftOpen() error {
	if !i.opened {
		return nil
	}
	return fmt.Errorf("process %d was sent SIGUSR1 and its debugger may still be open on 127.0.0.1:%d, where any local program can run code in it: restart the process to close it", i.pid, i.port)
}

// cpuProfile is a V8 CPU profile: a tree of calls, the node each sample was
// in and the microseconds since the sample before.
type cpuProfile struct {
	Nodes []struct {
		ID        int `json:"id"`
		CallFrame struct {
			Function string `json:"functionName"`
			URL      string `json:"url"`
			Line     int    `json:"lineNumber"`
		} `json:"callFrame"`
		Children []int `json:"children"`
	} `json:"nodes"`
	Samples    []int   `json:"samples"`
	TimeDeltas []int64 `json:"timeDeltas"`
}

// V8's names for the time it was in no JavaScript.
const (
	nodeRoot = "(root)"
	nodeIdle = "(idle)"
)

// nodeReading is profile's samples by stack, those of the idle event loop
// counted as waiting.
func nodeReading(profile cpuProfile) (Reading, error) {
	parents, frames := map[int]int{}, map[int]Frame{}
	for _, node := range profile.Nodes {
		call := node.CallFrame
		frame := Frame{Frame: stacks.Frame{Func: call.Function, File: strings.TrimPrefix(call.URL, "file://")}}
		if call.URL != "" {
			frame.Line = call.Line + 1 // V8 counts lines from 0
		}
		if frame.Func == "" {
			frame.Func = "(anonymous)"
		}
		frames[node.ID] = frame
		for _, child := range node.Children {
			parents[child] = node.ID
		}
	}
	counts := map[int]int64{}
	for _, id := range profile.Samples {
		if _, ok := frames[id]; !ok {
			return Reading{}, fmt.Errorf("a sample of the CPU profile is of node %d, which it does not have", id)
		}
		counts[id]++
	}
	reading := Reading{Basis: BasisWall, Unit: "samples", Caveat: nodeCaveat, Waiting: map[string]int{}}
	for _, node := range profile.Nodes {
		count := counts[node.ID]
		if count == 0 {
			continue
		}
		if frames[node.ID].Func == nodeIdle {
			reading.Waiting[nodeIdle] += int(count)
			continue
		}
		stack := Stack{Value: count}
		for id := node.ID; frames[id].Func != nodeRoot; {
			stack.Frames = append(stack.Frames, frames[id])
			parent, ok := parents[id]
			if !ok {
				break
			}
			id = parent
		}
		if len(stack.Frames) == 0 {
			continue // the sample that opens a profile is of its root
		}
		reading.Stacks = append(reading.Stacks, stack)
	}
	return reading, nil
}
