package stacks

import (
	"debug/gosym"
	"debug/macho"
	"errors"
	"fmt"
	"os"
	"strings"
)

// The ways a process's Go frames cannot be named from the binary on disk.
var (
	// ErrBinaryChanged is a binary on disk that is not the one the process
	// runs, whose names would be of other code.
	ErrBinaryChanged = errors.New("the binary on disk has changed since the process started")
	// ErrNoGoSymbols is a binary Go did not build.
	ErrNoGoSymbols = errors.New("the binary has no Go function table")
)

// The Mach-O load commands debug/macho leaves undecoded.
const (
	loadUUID = 0x1b
	loadMain = 0x80000028
)

// Unnamed reports whether a frame of the process's own program has no name.
func (s NativeSample) Unnamed() bool {
	found := false
	s.eachUnnamed(func(*NativeFrame, bool) { found = true })
	return found
}

// eachUnnamed calls visit with each unnamed frame of the process's own
// program, and whether it is the call the samples ended in.
func (s NativeSample) eachUnnamed(visit func(frame *NativeFrame, leaf bool)) {
	for _, thread := range s.Threads {
		for _, stack := range thread.Stacks {
			for i := range stack.Frames {
				if frame := &stack.Frames[i]; frame.Func == "" && s.Main.Holds(frame.Address) {
					visit(frame, i == 0)
				}
			}
		}
	}
}

// NameGoFrames names the unnamed frames of the process's own program from the
// Go function table of the binary at path, which a stripped Go binary keeps.
// It names none, and is an error, unless that binary's UUID is the one the
// process runs.
func (s NativeSample) NameGoFrames(path string) error {
	table, base, err := goFunctions(path, s.Main.UUID)
	if err != nil {
		return err
	}
	s.eachUnnamed(func(frame *NativeFrame, leaf bool) {
		nameCall(table, frame, frame.Address-s.Main.Load+base, leaf)
	})
	return nil
}

// nameCall names frame, a call at pc of table's binary. The address of a call
// that is not a leaf is the one its callee returns to, which may be of the
// line, or the function, after it.
func nameCall(table *gosym.Table, frame *NativeFrame, pc uint64, leaf bool) {
	if !leaf {
		pc--
	}
	if file, line, fn := table.PCToLine(pc); fn != nil {
		frame.Func, frame.File, frame.Line = fn.Name, file, line
	}
}

// goFunctions is the function table of the Go binary at path, which must have
// uuid, and the address its image is linked at.
func goFunctions(path, uuid string) (*gosym.Table, uint64, error) {
	binaries, closeAll, err := openMacho(path)
	if err != nil {
		return nil, 0, err
	}
	defer closeAll()
	var found []string
	for _, binary := range binaries {
		id := machoUUID(binary)
		if id == uuid {
			return goTable(binary, path)
		}
		found = append(found, id)
	}
	return nil, 0, fmt.Errorf("%w: %s is %s, the process runs %s", ErrBinaryChanged, path, strings.Join(found, " and "), uuid)
}

// openMacho is each architecture's binary in the file at path.
func openMacho(path string) ([]*macho.File, func(), error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	// It is only read: a failed close loses nothing.
	closeFile := func() { _ = file.Close() }
	fat, err := macho.NewFatFile(file)
	if err == nil {
		binaries := make([]*macho.File, len(fat.Arches))
		for i, arch := range fat.Arches {
			binaries[i] = arch.File
		}
		return binaries, closeFile, nil
	}
	if !errors.Is(err, macho.ErrNotFat) {
		closeFile()
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	thin, err := macho.NewFile(file)
	if err != nil {
		closeFile()
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	return []*macho.File{thin}, closeFile, nil
}

// machoCommand is binary's load command of kind, nil when it has none.
func machoCommand(binary *macho.File, kind uint32) []byte {
	for _, load := range binary.Loads {
		if raw := load.Raw(); len(raw) >= 24 && binary.ByteOrder.Uint32(raw) == kind {
			return raw
		}
	}
	return nil
}

func machoUUID(binary *macho.File) string {
	raw := machoCommand(binary, loadUUID)
	if raw == nil {
		return "without a UUID"
	}
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", raw[8:12], raw[12:14], raw[14:16], raw[16:18], raw[18:24]))
}

// goTable reads binary's Go function table, whose addresses are relative to
// the start of the Go code. The host's linker may put other code before it,
// so the start is found from the binary's entry point, a function of the table.
func goTable(binary *macho.File, path string) (*gosym.Table, uint64, error) {
	section := binary.Section("__gopclntab")
	if section == nil {
		return nil, 0, fmt.Errorf("%w: %s", ErrNoGoSymbols, path)
	}
	text, entry := binary.Segment("__TEXT"), machoCommand(binary, loadMain)
	if text == nil || entry == nil {
		return nil, 0, fmt.Errorf("read %s: it has no __TEXT segment or entry point", path)
	}
	data, err := section.Data()
	if err != nil {
		return nil, 0, fmt.Errorf("read the function table of %s: %w", path, err)
	}
	relative, err := gosym.NewTable(nil, gosym.NewLineTable(data, 0))
	if err != nil {
		return nil, 0, fmt.Errorf("read the function table of %s: %w", path, err)
	}
	offset, err := entryOffset(relative)
	if err != nil {
		return nil, 0, fmt.Errorf("read the function table of %s: %w", path, err)
	}
	table, err := gosym.NewTable(nil, gosym.NewLineTable(data, text.Addr+binary.ByteOrder.Uint64(entry[8:16])-offset))
	if err != nil {
		return nil, 0, fmt.Errorf("read the function table of %s: %w", path, err)
	}
	return table, text.Addr, nil
}

// entryOffset is where in table a darwin program starts: _rt0_<arch>_darwin
// when Go linked it, main when the host's linker did. It has one of them.
func entryOffset(table *gosym.Table) (uint64, error) {
	var entries []gosym.Func
	for _, fn := range table.Funcs {
		if fn.Name == "main" || (strings.HasPrefix(fn.Name, "_rt0_") && strings.HasSuffix(fn.Name, "_darwin")) {
			entries = append(entries, fn)
		}
	}
	if len(entries) != 1 {
		return 0, fmt.Errorf("it has %d functions a program starts at, want 1", len(entries))
	}
	return entries[0].Entry, nil
}
