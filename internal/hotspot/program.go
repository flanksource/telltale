package hotspot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// mapping is a part of a file a process has mapped.
type mapping struct {
	start, end, offset uint64
	path               string
	inode              uint64
}

// runningProgram is what a linux process runs, read while it did.
type runningProgram struct {
	maps []mapping
	path string
	// file is /proc/<pid>/exe, which is the binary the process runs even once
	// the file at its path is another.
	file    *os.File
	symbols *stacks.ELFGoSymbols
	noNames error
	// foreign is, by path, why the file there is not the one mapped, or nil.
	foreign map[string]error
	// unnamed is why calls of a binary that was sampled have no names.
	unnamed map[string]error
}

func readProgram(pid int) (*runningProgram, error) {
	text, err := os.ReadFile(fmt.Sprintf("/proc/%d/maps", pid))
	if err != nil {
		return nil, fmt.Errorf("read what process %d has mapped: %w", pid, err)
	}
	maps, err := parseMaps(string(text))
	if err != nil {
		return nil, err
	}
	link := fmt.Sprintf("/proc/%d/exe", pid)
	path, err := os.Readlink(link)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(link)
	if err != nil {
		return nil, fmt.Errorf("read the binary of process %d: %w", pid, err)
	}
	return newProgram(maps, path, file), nil
}

func newProgram(maps []mapping, path string, file *os.File) *runningProgram {
	program := &runningProgram{maps: maps, path: path, file: file, foreign: map[string]error{}, unnamed: map[string]error{}}
	program.symbols, program.noNames = stacks.ReadELFGoSymbols(file)
	for _, m := range maps {
		if _, seen := program.foreign[m.path]; !seen && strings.HasPrefix(m.path, "/") {
			program.foreign[m.path] = program.sameFile(m)
		}
	}
	return program
}

func (p *runningProgram) close() error { return p.file.Close() }

// parseMaps reads the mapped files of a /proc/<pid>/maps.
func parseMaps(text string) ([]mapping, error) {
	var maps []mapping
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		// address perms offset dev inode path, whose path may have spaces.
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return nil, fmt.Errorf("unknown line of a process's maps: %q", line)
		}
		if len(fields) == 5 {
			continue
		}
		from, to, _ := strings.Cut(fields[0], "-")
		start, startErr := strconv.ParseUint(from, 16, 64)
		end, endErr := strconv.ParseUint(to, 16, 64)
		offset, offsetErr := strconv.ParseUint(fields[2], 16, 64)
		inode, inodeErr := strconv.ParseUint(fields[4], 10, 64)
		if err := errors.Join(startErr, endErr, offsetErr, inodeErr); err != nil {
			return nil, fmt.Errorf("line of a process's maps %q: %w", line, err)
		}
		maps = append(maps, mapping{start: start, end: end, offset: offset, inode: inode, path: line[strings.Index(line, fields[5]):]})
	}
	return maps, nil
}

// sameFile is nil when the file at the path of m is the one the process has
// mapped, so that names read from it are of the code that runs.
func (p *runningProgram) sameFile(m mapping) error {
	if strings.HasSuffix(m.path, perfDeleted) {
		return fmt.Errorf("%s was replaced or deleted since the process loaded it", strings.TrimSuffix(m.path, perfDeleted))
	}
	info, err := os.Stat(m.path)
	if err != nil {
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Ino == m.inode {
		return nil
	}
	if m.path != p.path {
		return fmt.Errorf("%s is not the file the process loaded, which may be in a container", m.path)
	}
	// The program itself can still be compared by the ID its linker gave it.
	return stacks.SameBuild(p.file, m.path)
}

// name is call with the name of the code the process runs, or without one.
func (p *runningProgram) name(call stacks.NativeFrame, leaf bool) stacks.NativeFrame {
	foreign := p.foreign[call.Image]
	if foreign != nil {
		call.Func = ""
	}
	if call.Func != "" {
		return call
	}
	if call.Image != p.path || p.symbols == nil {
		if foreign == nil && call.Image == p.path {
			foreign = p.noNames
		}
		if foreign != nil {
			p.unnamed[call.Image] = foreign
		}
		return call
	}
	for _, m := range p.maps {
		if m.path == p.path && call.Address >= m.start && call.Address < m.end {
			return p.symbols.Name(call, call.Address-m.start+m.offset, leaf)
		}
	}
	return call
}

// notes are the binaries whose calls have no names, and why.
func (p *runningProgram) notes() []string {
	var notes []string
	for path, err := range p.unnamed {
		notes = append(notes, fmt.Sprintf("Symbols for %s are unavailable, so its calls are shown by address: %v", filepath.Base(path), err))
	}
	slices.Sort(notes)
	return notes
}
