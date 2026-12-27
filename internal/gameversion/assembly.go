package gameversion

import (
	"bytes"
	"encoding/binary"
	"errors"
	"iter"
	"math"
)

// The metadata tables read here, by their number in ECMA-335 II.22, and those only an index width
// depends on.
const (
	tableModule = iota
	tableTypeRef
	tableTypeDef
	tableFieldPtr
	tableField
	tableMethodPtr
	tableMethodDef
	tableParamPtr
	tableParam
	tableInterfaceImpl
	tableMemberRef
	tableConstant

	tableProperty    = 0x17
	tableModuleRef   = 0x1a
	tableTypeSpec    = 0x1b
	tableAssemblyRef = 0x23

	// tablesRead is how many tables, from the first, have their rows located.
	tablesRead = tableConstant + 1
	tableCount = 64
)

// maxNameBytes bounds a name read from the assembly.
const maxNameBytes = 256

var (
	errNotAssembly = errors.New("its code is not a .NET assembly")
	errLayout      = errors.New("its code has an unknown layout")
)

// assembly is the metadata of one .NET assembly, as ECMA-335 partition II lays it out. Every read is
// bounds-checked: one past the end returns zero and sets short.
type assembly struct {
	image    []byte
	sections []section
	names    []byte
	blobs    []byte
	tables   []byte

	rows    [tableCount]int
	offset  [tablesRead]int
	rowSize [tablesRead]int
	// nameWidth, guidWidth and blobWidth are the bytes an index into each heap takes.
	nameWidth, guidWidth, blobWidth int

	short bool
}

// section maps a range of the loaded image to its bytes in the file.
type section struct{ address, size, offset int }

// constant is one compile-time integer of a type.
type constant struct {
	name  []byte
	value int
}

// u16 reads two bytes of b at off.
func (a *assembly) u16(b []byte, off int) int {
	if off < 0 || off > len(b)-2 {
		a.short = true
		return 0
	}
	return int(binary.LittleEndian.Uint16(b[off:]))
}

// u32 reads four bytes of b at off.
func (a *assembly) u32(b []byte, off int) int {
	if off < 0 || off > len(b)-4 {
		a.short = true
		return 0
	}
	return int(binary.LittleEndian.Uint32(b[off:]))
}

// index reads an index of width bytes, two or four.
func (a *assembly) index(b []byte, off, width int) int {
	if width == 4 {
		return a.u32(b, off)
	}
	return a.u16(b, off)
}

// from returns b from off on, or nil past its end.
func (a *assembly) from(b []byte, off int) []byte {
	if off < 0 || off > len(b) {
		a.short = true
		return nil
	}
	return b[off:]
}

// openAssembly locates the metadata of the assembly in image.
func openAssembly(image []byte) (*assembly, error) {
	a := &assembly{image: image}
	metadata := a.metadata()
	const signature = 0x424A5342
	if a.short || a.u32(metadata, 0) != signature {
		return nil, errNotAssembly
	}
	a.streams(metadata)
	if a.short || a.tables == nil || a.names == nil || a.blobs == nil {
		return nil, errLayout
	}
	if !a.locateTables() {
		return nil, errLayout
	}
	return a, nil
}

// metadata follows the file's headers to the start of its metadata.
func (a *assembly) metadata() []byte {
	const (
		headerPointer = 0x3c
		peSignature   = 0x4550
		plainImage    = 0x10b
		wideImage     = 0x20b
		sectionBytes  = 40
		cliDirectory  = 14
	)
	pe := a.u32(a.image, headerPointer)
	if a.u32(a.image, pe) != peSignature {
		a.short = true
		return nil
	}
	count, optionalBytes := a.u16(a.image, pe+6), a.u16(a.image, pe+20)
	optional := pe + 24
	directories := optional
	switch a.u16(a.image, optional) {
	case plainImage:
		directories += 96
	case wideImage:
		directories += 112
	default:
		a.short = true
		return nil
	}
	for i := range count {
		s := optional + optionalBytes + i*sectionBytes
		a.sections = append(a.sections, section{
			address: a.u32(a.image, s+12), size: a.u32(a.image, s+16), offset: a.u32(a.image, s+20),
		})
	}
	cli := a.at(a.u32(a.image, directories+cliDirectory*8))
	return a.at(a.u32(cli, 8))
}

// at returns the file's bytes from the image address on.
func (a *assembly) at(address int) []byte {
	for _, s := range a.sections {
		if address >= s.address && address-s.address < s.size {
			return a.from(a.image, s.offset+address-s.address)
		}
	}
	a.short = true
	return nil
}

// streams finds the heaps and the tables among the metadata's streams.
func (a *assembly) streams(metadata []byte) {
	off := 16 + a.u32(metadata, 12)
	count := a.u16(metadata, off+2)
	off += 4
	for range count {
		start, size := a.u32(metadata, off), a.u32(metadata, off+4)
		name := a.text(a.from(metadata, off+8))
		if a.short {
			return
		}
		// A name ends in at least one zero byte and is padded to four.
		off += 8 + (len(name)/4+1)*4
		body := a.from(metadata, start)
		if len(body) < size {
			a.short = true
			return
		}
		switch string(name) {
		case "#~":
			a.tables = body[:size]
		case "#Strings":
			a.names = body[:size]
		case "#Blob":
			a.blobs = body[:size]
		}
	}
}

// text returns the zero-terminated name at the start of b, without copying it.
func (a *assembly) text(b []byte) []byte {
	b = b[:min(len(b), maxNameBytes)]
	end := bytes.IndexByte(b, 0)
	if end < 0 {
		a.short = true
		return nil
	}
	return b[:end]
}

// locateTables reads the size of every table and where those read here begin, and reports whether
// they all lie within the file.
func (a *assembly) locateTables() bool {
	width := func(bit int) int {
		if a.u16(a.tables, 6)&bit != 0 {
			return 4
		}
		return 2
	}
	a.nameWidth, a.guidWidth, a.blobWidth = width(1), width(2), width(4)
	// One bit for each table that has rows, 32 to a word.
	present := [2]int{a.u32(a.tables, 8), a.u32(a.tables, 12)}
	off := 24
	for t := range tableCount {
		if present[t/32]>>(t%32)&1 == 1 {
			a.rows[t] = a.u32(a.tables, off)
			off += 4
		}
	}

	typeOrRef := a.coded(2, tableTypeDef, tableTypeRef, tableTypeSpec)
	a.rowSize = [tablesRead]int{
		tableModule:        2 + a.nameWidth + 3*a.guidWidth,
		tableTypeRef:       a.coded(2, tableModule, tableModuleRef, tableAssemblyRef, tableTypeRef) + 2*a.nameWidth,
		tableTypeDef:       4 + 2*a.nameWidth + typeOrRef + a.wide(tableField) + a.wide(tableMethodDef),
		tableFieldPtr:      a.wide(tableField),
		tableField:         2 + a.nameWidth + a.blobWidth,
		tableMethodPtr:     a.wide(tableMethodDef),
		tableMethodDef:     8 + a.nameWidth + a.blobWidth + a.wide(tableParam),
		tableParamPtr:      a.wide(tableParam),
		tableParam:         4 + a.nameWidth,
		tableInterfaceImpl: a.wide(tableTypeDef) + typeOrRef,
		tableMemberRef: a.coded(3, tableTypeDef, tableTypeRef, tableModuleRef, tableMethodDef, tableTypeSpec) +
			a.nameWidth + a.blobWidth,
		tableConstant: 2 + a.coded(2, tableField, tableParam, tableProperty) + a.blobWidth,
	}
	for t := range tablesRead {
		a.offset[t] = off
		off += a.rows[t] * a.rowSize[t]
	}
	return !a.short && off <= len(a.tables)
}

// wide is the bytes a row number of table t takes.
func (a *assembly) wide(t int) int {
	if a.rows[t] > math.MaxUint16 {
		return 4
	}
	return 2
}

// coded is the bytes a row number of any of tables takes with bits of it saying which.
func (a *assembly) coded(bits int, tables ...int) int {
	for _, t := range tables {
		if a.rows[t] >= 1<<(16-bits) {
			return 4
		}
	}
	return 2
}

// row returns row i of table t, counted from one.
func (a *assembly) row(t, i int) []byte {
	if i < 1 || i > a.rows[t] {
		a.short = true
		return nil
	}
	start := a.offset[t] + (i-1)*a.rowSize[t]
	return a.tables[start : start+a.rowSize[t]]
}

// typeDef is one type: its fields and methods are the rows from first up to, not including, last.
type typeDef struct{ firstField, lastField, firstMethod, lastMethod int }

// typeNamed returns the type called name that is in no namespace, and false when there is none or more
// than one.
func (a *assembly) typeNamed(name string) (found typeDef, ok bool) {
	fields := 4 + 2*a.nameWidth + a.coded(2, tableTypeDef, tableTypeRef, tableTypeSpec)
	methods := fields + a.wide(tableField)
	for i := 1; i <= a.rows[tableTypeDef]; i++ {
		row := a.row(tableTypeDef, i)
		if !a.named(a.index(row, 4, a.nameWidth), name) || !a.named(a.index(row, 4+a.nameWidth, a.nameWidth), "") {
			continue
		}
		if ok {
			return typeDef{}, false
		}
		ok = true
		found = typeDef{
			firstField: a.index(row, fields, a.wide(tableField)), lastField: a.rows[tableField] + 1,
			firstMethod: a.index(row, methods, a.wide(tableMethodDef)), lastMethod: a.rows[tableMethodDef] + 1,
		}
		if i < a.rows[tableTypeDef] {
			next := a.row(tableTypeDef, i+1)
			found.lastField = a.index(next, fields, a.wide(tableField))
			found.lastMethod = a.index(next, methods, a.wide(tableMethodDef))
		}
	}
	return found, ok
}

// named reports whether the name at off in the name heap is want.
func (a *assembly) named(off int, want string) bool {
	b := a.from(a.names, off)
	return len(b) > len(want) && string(b[:len(want)]) == want && b[len(want)] == 0
}

// constants yields the 32-bit integer constants of t, one at a time: a hostile file can hold millions.
func (a *assembly) constants(t typeDef) iter.Seq[constant] {
	const (
		// parentField tags a constant's owner as a field.
		parentField, parentBits = 0, 2
	)
	parentWidth := a.coded(parentBits, tableField, tableParam, tableProperty)
	return func(yield func(constant) bool) {
		for i := 1; i <= a.rows[tableConstant]; i++ {
			row := a.row(tableConstant, i)
			parent := a.index(row, 2, parentWidth)
			field := parent >> parentBits
			if parent&(1<<parentBits-1) != parentField || field < t.firstField || field >= t.lastField {
				continue
			}
			value, ok := a.integer(int(row[0]), a.index(row, 2+parentWidth, a.blobWidth))
			if !ok {
				continue
			}
			name := a.text(a.from(a.names, a.index(a.row(tableField, field), 2, a.nameWidth)))
			if a.short || !yield(constant{name: name, value: value}) {
				return
			}
		}
	}
}

// integer reads the constant of type kind at off in the blob heap, a negative one as the large number
// its bytes also mean, and reports false when its type is not a 32-bit integer.
func (a *assembly) integer(kind, off int) (value int, ok bool) {
	const (
		typeInt32, typeUint32 = 0x08, 0x09
		valueBytes            = 4
	)
	if kind != typeInt32 && kind != typeUint32 {
		return 0, false
	}
	// A blob is its length, here in one byte, then its bytes.
	blob := a.from(a.blobs, off)
	if len(blob) <= valueBytes || blob[0] != valueBytes {
		a.short = true
		return 0, true
	}
	return a.u32(blob, 1), true
}

// initialArgs returns the integers t's type initialiser passes to the first object it creates, nil
// unless that is an object of class put in the field of t called field.
func (a *assembly) initialArgs(t typeDef, class, field string) []int {
	created, ok := a.typeNamed(class)
	if !ok {
		return nil
	}
	for i := t.firstMethod; i < t.lastMethod && i <= a.rows[tableMethodDef]; i++ {
		row := a.row(tableMethodDef, i)
		if !a.named(a.index(row, 8, a.nameWidth), ".cctor") {
			continue
		}
		first, ok := firstObject(a.code(a.u32(row, 0)))
		if !ok || first.constructor < created.firstMethod || first.constructor >= created.lastMethod ||
			first.field < t.firstField || first.field >= t.lastField ||
			!a.named(a.index(a.row(tableField, first.field), 2, a.nameWidth), field) {
			return nil
		}
		return first.args
	}
	return nil
}

// code returns the instructions of the method body at an image address.
func (a *assembly) code(address int) []byte {
	const (
		formatBits, tinyFormat = 3, 2
		fatHeaderBytes         = 12
	)
	body := a.at(address)
	if len(body) == 0 {
		return nil
	}
	start, size := 1, int(body[0]>>2)
	if body[0]&formatBits != tinyFormat {
		start, size = fatHeaderBytes, a.u32(body, 4)
	}
	code := a.from(body, start)
	return code[:min(len(code), size)]
}

// newObject is an object a type initialiser creates: the integers it passes, and the rows of the
// constructor it calls and of the static field it puts the object in.
type newObject struct {
	args               []int
	constructor, field int
}

// firstObject returns the first object code creates, and false when code does anything else before it,
// passes a negative number or more than a version has, or uses another assembly's constructor or field.
func firstObject(code []byte) (first newObject, ok bool) {
	const (
		create, storeStatic = 0x73, 0x80
		// Each of the two instructions is one byte and a token.
		tokenBytes, createBytes = 4, 5
	)
	var args []int
	for len(args) <= gameVersionParts {
		n, size := pushed(code)
		if size == 0 {
			break
		}
		args = append(args, n)
		code = code[size:]
	}
	if len(args) > gameVersionParts || len(code) < 2*createBytes ||
		code[0] != create || code[createBytes] != storeStatic {
		return newObject{}, false
	}
	constructor, own := tokenRow(code[1:createBytes], tableMethodDef)
	field, stored := tokenRow(code[createBytes+1:createBytes+1+tokenBytes], tableField)
	return newObject{args: args, constructor: constructor, field: field}, own && stored
}

// pushed returns the integer the first instruction of code pushes and the instruction's size, which is
// 0 when it does anything else or the integer is negative.
func pushed(code []byte) (n, size int) {
	const (
		pushZero, pushEight = 0x16, 0x1e
		pushByte, pushInt   = 0x1f, 0x20
	)
	switch {
	case len(code) > 0 && code[0] >= pushZero && code[0] <= pushEight:
		return int(code[0] - pushZero), 1
	case len(code) > 1 && code[0] == pushByte && code[1] <= math.MaxInt8:
		return int(code[1]), 2
	case len(code) > 4 && code[0] == pushInt && code[4] <= math.MaxInt8:
		return int(binary.LittleEndian.Uint32(code[1:])), 5
	}
	return 0, 0
}

// tokenRow returns the row a token names, and false when it is of another table than the wanted one.
func tokenRow(token []byte, table int) (int, bool) {
	const tableShift, rowMask = 24, 1<<24 - 1
	n := int(binary.LittleEndian.Uint32(token))
	return n & rowMask, n>>tableShift == table
}
