package appsign

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	macho "github.com/blacktop/go-macho"
	"github.com/blacktop/go-macho/pkg/codesign"
	codetypes "github.com/blacktop/go-macho/pkg/codesign/types"
	"github.com/blacktop/go-macho/types"
)

// slice is what a program has for one architecture.
type slice struct {
	cpu    types.CPU
	subCPU types.CPUSubtype
	data   []byte
}

func (s slice) architecture() (string, error) {
	switch s.cpu {
	case types.CPUAmd64:
		return "x86_64", nil
	case types.CPUArm64:
		return "arm64", nil
	default:
		return "", fmt.Errorf("it has the architecture %s, and only x86_64 and arm64 can be signed", s.cpu)
	}
}

func splitSlices(program []byte) ([]slice, error) {
	fat, err := macho.NewFatFile(bytes.NewReader(program))
	if errors.Is(err, macho.ErrNotFat) {
		file, err := macho.NewFile(bytes.NewReader(program))
		if err != nil {
			return nil, err
		}
		return []slice{{cpu: file.CPU, subCPU: file.SubCPU, data: program}}, nil
	}
	if err != nil {
		return nil, err
	}
	var found []slice
	for _, a := range fat.Arches {
		end := uint64(a.Offset) + uint64(a.Size)
		if end > uint64(len(program)) {
			return nil, fmt.Errorf("the part for %s ends after the file", a.CPU)
		}
		found = append(found, slice{cpu: a.CPU, subCPU: a.SubCPU, data: program[a.Offset:end]})
	}
	return found, nil
}

// joinSlices makes a universal program, or one for one architecture as it is.
func joinSlices(parts []slice) []byte {
	if len(parts) == 1 {
		return parts[0].data
	}
	const alignment = 14 // as a power of 2: the pages of arm64
	header := binary.BigEndian.AppendUint32(nil, uint32(types.MagicFat))
	header = binary.BigEndian.AppendUint32(header, uint32(len(parts))) //nolint:gosec // two at most
	var program []byte
	offset := 1 << alignment
	for _, p := range parts {
		for _, field := range []uint32{uint32(p.cpu), uint32(p.subCPU), uint32(offset), uint32(len(p.data)), alignment} { //nolint:gosec // read from such fields
			header = binary.BigEndian.AppendUint32(header, field)
		}
		program = append(program, make([]byte, offset-(1<<alignment)-len(program))...)
		program = append(program, p.data...)
		offset = (offset + len(p.data) + 1<<alignment - 1) >> alignment << alignment
	}
	return append(append(header, make([]byte, 1<<alignment-len(header))...), program...)
}

// embed is given what a signature is over, and gives the CMS signature to embed.
type embed func(name string, codeDirectory []byte) ([]byte, error)

// identity is how others recognize a program that was signed.
type identity struct {
	cdHash      []byte
	requirement string
}

// program is one executable of an app.
type program struct {
	name string
	data []byte
	// info and resources are only for the main one, which seals the rest of the app.
	info, resources []byte
}

// sign gives the program with a new signature for each architecture. Everything else
// about it, such as its identifier and entitlements, is from the signature it has.
func (p program) sign(chain []*x509.Certificate, with embed) (signed []byte, first identity, err error) {
	parts, err := splitSlices(p.data)
	if err != nil {
		return nil, first, fmt.Errorf("%s: %w", p.name, err)
	}
	for i := range parts {
		architecture, err := parts[i].architecture()
		if err != nil {
			return nil, first, fmt.Errorf("%s: %w", p.name, err)
		}
		name := fmt.Sprintf("%s (%s)", p.name, architecture)
		var found identity
		if parts[i].data, found, err = p.signSlice(parts[i].data, chain, func(codeDirectory []byte) ([]byte, error) { return with(name, codeDirectory) }); err != nil {
			return nil, first, fmt.Errorf("%s: %w", name, err)
		}
		if i == 0 {
			first = found
		}
	}
	return joinSlices(parts), first, nil
}

func (p program) signSlice(data []byte, chain []*x509.Certificate, with func([]byte) ([]byte, error)) ([]byte, identity, error) {
	var found identity
	file, err := macho.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, found, err
	}
	has := file.CodeSignature()
	if has == nil || len(has.CodeDirectories) == 0 {
		return nil, found, errors.New("it has no signature to take the identifier from: sign it ad hoc first, with codesign --sign -")
	}
	flags := has.CodeDirectories[0].Header.Flags
	if flags&codetypes.RUNTIME == 0 {
		return nil, found, errors.New("it does not have the hardened runtime, which Apple needs to notarize it: build it with codesign --options runtime")
	}
	rootFirst := slices.Clone(chain)
	slices.Reverse(rootFirst)
	var refused error
	config := &codesign.Config{
		TeamID: teamOf(chain[0]), Flags: flags &^ codetypes.ADHOC, CertChain: rootFirst, InfoPlist: p.info,
		SignerFunction: func(codeDirectory []byte) ([]byte, error) {
			sum := sha256.Sum256(codeDirectory)
			found.cdHash = sum[:20]
			var signature []byte
			signature, refused = with(codeDirectory)
			return signature, refused
		},
	}
	if p.resources != nil {
		sum := sha256.Sum256(p.resources)
		config.ResourceDirSlotHash = sum[:]
	}
	if err := file.CodeSign(config); refused != nil {
		return nil, found, refused
	} else if err != nil {
		return nil, found, err
	}
	var signed bytes.Buffer
	if err := file.SaveBuffer(&signed); err != nil {
		return nil, found, err
	}
	found.requirement, err = requirementOf(signed.Bytes())
	return signed.Bytes(), found, err
}

func requirementOf(signed []byte) (string, error) {
	file, err := macho.NewFile(bytes.NewReader(signed))
	if err != nil {
		return "", err
	}
	for _, r := range file.CodeSignature().Requirements {
		if r.Type == codetypes.DesignatedRequirementType {
			return r.Detail, nil
		}
	}
	return "", errors.New("the new signature has no designated requirement")
}
