package stacks

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// NativeSample is what macOS's sample reported of a process: every thread's
// stacks, seen once a millisecond whether the thread ran or waited, so its
// counts are wall-clock samples and not CPU time.
type NativeSample struct {
	// Main is the process's own program.
	Main    NativeImage
	Threads []NativeThread
}

// NativeImage is a binary a process has loaded, from Load to End. UUID is of
// the one it runs, which the file at its path may no longer be.
type NativeImage struct {
	Name      string
	UUID      string
	Load, End uint64
}

// Holds reports whether address is in the image.
func (i NativeImage) Holds(address uint64) bool { return address >= i.Load && address <= i.End }

// NativeThread is one thread's samples, by the stack they ended in.
type NativeThread struct {
	Name    string
	Samples int
	Stacks  []NativeStack
}

// NativeStack is a stack, innermost frame first, and the samples that ended
// in it.
type NativeStack struct {
	Samples int
	Frames  []NativeFrame
}

// NativeFrame is one call. Func is empty when the sampler had no symbol for
// it, and Image when its address is in no binary, as jitted code is. The
// sampler reads its symbols from the process, so those it has are right even
// once the binary on disk changed.
type NativeFrame struct {
	Func    string
	File    string
	Line    int
	Image   string
	Address uint64
}

const unknownSymbol, unknownImage = "???", "<unknown binary>"

var (
	sampleLoad = regexp.MustCompile(`(?m)^Load Address:\s+0x([0-9a-f]+)$`)
	// sampleImage is a line of the binary images; + marks the process's own.
	sampleImage = regexp.MustCompile(`(?m)^\s*0x([0-9a-f]+) -\s+0x([0-9a-f]+) \+(.+?) \(.*\) <([0-9A-F-]{36})> `)
	// sampleNode is a line of the call graph: its indent, the samples in it
	// or its callees, and the call or thread.
	sampleNode = regexp.MustCompile(`^([ +!:|]*)(\d+) (.+)$`)
	// sampleCall is a call: its symbol, its binary, where in either it is, the
	// first of its addresses, and its source line when that is known.
	sampleCall = regexp.MustCompile(`^(.+?)  \(in (.+?)\)(?:  load address 0x[0-9a-f]+)?(?: \+ [0-9a-fx,.]+)?  \[0x([0-9a-f]+)[^\]]*\](?:  (.+?):(\d+)[\d,.]*)?$`)
)

// ParseNativeSample reads the report macOS's sample writes. A line of its
// call graph it does not know is an error, as leaving it out would misreport
// where the time went.
func ParseNativeSample(text string) (NativeSample, error) {
	_, graph, found := strings.Cut(text, "\nCall graph:\n")
	if !found {
		return NativeSample{}, errors.New("parse sample report: it has no call graph")
	}
	graph, _, _ = strings.Cut(graph, "\n\n")
	threads, err := parseCallGraph(graph)
	if err != nil {
		return NativeSample{}, fmt.Errorf("parse sample report: %w", err)
	}
	main, err := mainImage(text)
	if err != nil {
		return NativeSample{}, fmt.Errorf("parse sample report: %w", err)
	}
	return NativeSample{Main: main, Threads: threads}, nil
}

// mainImage is the binary image loaded at the report's load address.
func mainImage(text string) (NativeImage, error) {
	load := sampleLoad.FindStringSubmatch(text)
	if load == nil {
		return NativeImage{}, errors.New("it has no load address")
	}
	for _, image := range sampleImage.FindAllStringSubmatch(text, -1) {
		if image[1] != load[1] {
			continue
		}
		start, startErr := strconv.ParseUint(image[1], 16, 64)
		end, endErr := strconv.ParseUint(image[2], 16, 64)
		if err := errors.Join(startErr, endErr); err != nil {
			return NativeImage{}, fmt.Errorf("binary image %q: %w", image[0], err)
		}
		return NativeImage{Name: image[3], UUID: image[4], Load: start, End: end}, nil
	}
	return NativeImage{}, fmt.Errorf("no binary image is loaded at 0x%s", load[1])
}

// graphNode is a call of the graph on the path to the line being read.
type graphNode struct {
	column  int
	samples int
	frame   NativeFrame
}

// parseCallGraph reads the threads of a call graph, whose lines are indented
// under their caller's and count the samples of every callee, so those that
// ended in a call are its own less its callees'.
func parseCallGraph(graph string) ([]NativeThread, error) {
	var threads []NativeThread
	var path []graphNode
	unwind := func(column int) error {
		for len(path) > 0 && path[len(path)-1].column >= column {
			leaf := path[len(path)-1]
			if leaf.samples < 0 {
				return fmt.Errorf("the calls %s made have more samples than it", leaf.frame.Func)
			}
			if leaf.samples > 0 {
				thread := &threads[len(threads)-1]
				thread.Stacks = append(thread.Stacks, NativeStack{Samples: leaf.samples, Frames: innermostFirst(path)})
			}
			path = path[:len(path)-1]
		}
		return nil
	}
	for _, line := range strings.Split(graph, "\n") {
		node := sampleNode.FindStringSubmatch(line)
		if node == nil {
			return nil, fmt.Errorf("unknown call graph line %q", line)
		}
		column := len(node[1])
		samples, err := strconv.Atoi(node[2])
		if err != nil {
			return nil, fmt.Errorf("call graph line %q: %w", line, err)
		}
		if err := unwind(column); err != nil {
			return nil, err
		}
		if strings.HasPrefix(node[3], "Thread_") {
			threads = append(threads, NativeThread{Name: strings.TrimSpace(node[3]), Samples: samples})
			continue
		}
		frame, err := parseCall(node[3])
		if err != nil {
			return nil, err
		}
		if len(threads) == 0 {
			return nil, fmt.Errorf("call %q is of no thread", node[3])
		}
		if len(path) > 0 {
			path[len(path)-1].samples -= samples
		}
		path = append(path, graphNode{column: column, samples: samples, frame: frame})
	}
	if err := unwind(0); err != nil {
		return nil, err
	}
	if len(threads) == 0 {
		return nil, errors.New("its call graph has no thread")
	}
	return threads, nil
}

func parseCall(text string) (NativeFrame, error) {
	call := sampleCall.FindStringSubmatch(strings.TrimRight(text, " "))
	if call == nil {
		return NativeFrame{}, fmt.Errorf("unknown call %q", text)
	}
	address, err := strconv.ParseUint(call[3], 16, 64)
	if err != nil {
		return NativeFrame{}, fmt.Errorf("call %q: %w", text, err)
	}
	frame := NativeFrame{Func: call[1], Image: call[2], File: call[4], Address: address}
	if frame.Func == unknownSymbol {
		frame.Func = ""
	}
	if frame.Image == unknownImage {
		frame.Image = ""
	}
	if call[5] != "" {
		if frame.Line, err = strconv.Atoi(call[5]); err != nil {
			return NativeFrame{}, fmt.Errorf("call %q: %w", text, err)
		}
	}
	return frame, nil
}

func innermostFirst(path []graphNode) []NativeFrame {
	frames := make([]NativeFrame, len(path))
	for i, node := range path {
		frames[len(path)-1-i] = node.frame
	}
	return frames
}

// waits are the system calls a thread is in only while it is blocked.
var waits = setOf(
	"__psynch_cvwait", "__psynch_mutexwait", "__psynch_rw_rdlock", "__psynch_rw_wrlock", "__ulock_wait", "__ulock_wait2",
	"__semwait_signal", "__semwait_signal_nocancel", "semaphore_wait_trap", "semaphore_timedwait_trap", "semaphore_wait_signal_trap", "semaphore_timedwait_signal_trap",
	"__sem_wait", "__sem_wait_nocancel", "sem_wait", "sem_wait_nocancel",
	"mach_msg_trap", "mach_msg2_trap", "mach_msg_overwrite_trap", "__workq_kernreturn",
	"kevent", "__kevent", "kevent64", "kevent_id", "kevent_qos", "__select", "__select_nocancel", "__pselect", "poll", "__poll", "__poll_nocancel",
	"__wait4", "__wait4_nocancel", "__waitid", "__waitid_nocancel", "__sigwait", "__sigwait_nocancel", "__sigsuspend", "__sigsuspend_nocancel",
	"__accept", "__accept_nocancel", "accept",
)

// blockers are the system calls that wait for their data when there is none
// yet, and otherwise run: one sample cannot tell which.
var blockers = setOf(
	"read", "__read_nocancel", "readv", "pread", "write", "__write_nocancel", "writev", "pwrite",
	"__recvfrom", "__recvfrom_nocancel", "__recvmsg", "__recvmsg_nocancel", "__sendto", "__sendto_nocancel", "__sendmsg", "__sendmsg_nocancel",
	"__connect", "__connect_nocancel", "__open", "__open_nocancel", "__fcntl", "__fcntl_nocancel", "flock", "fsync", "__ioctl",
)

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// MayBlock reports whether name is a system call whose samples may be of a
// thread waiting for data rather than of one running.
func MayBlock(name string) bool { return blockers[name] }

// Running are the stacks of threads that were not waiting, and the samples
// left out by the call they waited in. A call that may block (MayBlock) is a
// wait in a thread that spent every sample there; elsewhere it is kept.
//
// What is kept is where threads were outside a known wait, not CPU time: a
// thread that was ready but had no core to run on is in it too.
func (s NativeSample) Running() ([]NativeStack, map[string]int) {
	var running []NativeStack
	waiting := map[string]int{}
	for _, thread := range s.Threads {
		for _, stack := range thread.Stacks {
			leaf := stack.Frames[0].Func
			if waits[leaf] || (blockers[leaf] && stack.Samples == thread.Samples) {
				waiting[leaf] += stack.Samples
				continue
			}
			running = append(running, stack)
		}
	}
	return running, waiting
}
