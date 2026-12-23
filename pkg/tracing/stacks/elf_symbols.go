package stacks

import (
	"bytes"
	"debug/elf"
	"debug/gosym"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ELFGoSymbols names the calls of a Go binary of linux from its function
// table, which a stripped one keeps.
type ELFGoSymbols struct {
	table *gosym.Table
	loads []elf.ProgHeader
}

// ReadELFGoSymbols reads the function table of a Go binary. One Go did not
// build is ErrNoGoSymbols. One the host's linker built, with cgo, is an error
// too: nothing left in it says where its Go code starts.
func ReadELFGoSymbols(binary io.ReaderAt) (*ELFGoSymbols, error) {
	file, err := elf.NewFile(binary)
	if err != nil {
		return nil, err
	}
	section := file.Section(".gopclntab")
	if section == nil {
		section = file.Section(".data.rel.ro.gopclntab") // position-independent
	}
	text := file.Section(".text")
	if section == nil || text == nil {
		return nil, ErrNoGoSymbols
	}
	data, err := section.Data()
	if err != nil {
		return nil, fmt.Errorf("read the function table: %w", err)
	}
	table, err := gosym.NewTable(nil, gosym.NewLineTable(data, text.Addr))
	if err != nil {
		return nil, fmt.Errorf("read the function table: %w", err)
	}
	entry := table.PCToFunc(file.Entry)
	if entry == nil || entry.Entry != file.Entry || !strings.HasPrefix(entry.Name, "_rt0_") {
		return nil, errors.New("where its Go code starts is unknown, as the host's linker built it")
	}
	symbols := &ELFGoSymbols{table: table}
	for _, program := range file.Progs {
		if program.Type == elf.PT_LOAD {
			symbols.loads = append(symbols.loads, program.ProgHeader)
		}
	}
	return symbols, nil
}

// Name is frame named by the code at offset in the binary, as it is when the
// table has none.
func (s *ELFGoSymbols) Name(frame NativeFrame, offset uint64, leaf bool) NativeFrame {
	for _, load := range s.loads {
		if offset >= load.Off && offset < load.Off+load.Filesz {
			nameCall(s.table, &frame, offset-load.Off+load.Vaddr, leaf)
			return frame
		}
	}
	return frame
}

// SameBuild is nil when the ELF binary at path has the build ID of running,
// and ErrBinaryChanged when it has another or either has none.
func SameBuild(running io.ReaderAt, path string) error {
	runs, err := elf.NewFile(running)
	if err != nil {
		return err
	}
	onDisk, err := elf.Open(path)
	if err != nil {
		return err
	}
	// It is only read: a failed close loses nothing.
	defer func() { _ = onDisk.Close() }()
	ours, err := buildID(runs)
	if err != nil {
		return err
	}
	theirs, err := buildID(onDisk)
	if err != nil {
		return err
	}
	if ours == nil || !bytes.Equal(ours, theirs) {
		return fmt.Errorf("%w: build ID of %s is %x, the process runs %x", ErrBinaryChanged, path, theirs, ours)
	}
	return nil
}

// buildID is the note the linker identified file with, nil when it has none.
func buildID(file *elf.File) ([]byte, error) {
	for _, name := range []string{".note.gnu.build-id", ".note.go.buildid"} {
		if section := file.Section(name); section != nil {
			return section.Data()
		}
	}
	return nil, nil
}
