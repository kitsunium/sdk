package ndjson

import (
	"bytes"
	stdjson "encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"reflect"
	"slices"
	"unsafe"

	"github.com/kitsunium/sdk/internal/core/data/codec"
	corendjson "github.com/kitsunium/sdk/internal/core/data/codec/ndjson"
	"github.com/kitsunium/sdk/internal/core/data/codec/scratch"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// scannerMaxCapacity caps a single NDJSON record at 10 MiB; beyond that the
// record likely represents a consumer bug or a corrupt stream. Enforced
// directly by the line splitter — no scanner buffer involved.
const scannerMaxCapacity int = 10 * 1024 * 1024

// maxReservedRecords caps the slots Unmarshal reserves before it has decoded
// a record (#1098): an input of N lines that fails at its first one, or whose
// lines are mostly blank, must not cost N slots up front. Past it the output
// grows geometrically, by records actually decoded.
const maxReservedRecords int = 4096

// The registered singleton. Its aliases are literals in MIMETypes and
// Extensions, not package tables: Register reads them through the Codec
// interface, which orders no table before this initialiser (see
// core/data/codec.Register).
var (
	//: register the singleton and expose it as a typed package var.
	Codec codec.Codec = codec.Register(&ndjsonCodec{})
)

// ndjsonCodec is the concrete Codec implementation for NDJSON.
type ndjsonCodec struct{}

// New returns an NDJSON codec instance.
func New() codec.Codec {
	//: stateless — one singleton is enough for the whole process.
	return Codec
}

// Name implements codec.Codec.
func (*ndjsonCodec) Name() string {
	//: canonical identifier.
	return "ndjson"
}

// MIMETypes lists every MIME alias.
func (*ndjsonCodec) MIMETypes() []string {
	//: a fresh literal the caller owns; no package variable is read when Register calls this.
	return []string{"application/x-ndjson", "application/jsonl"}
}

// Extensions lists every file extension.
func (*ndjsonCodec) Extensions() []string {
	//: a fresh literal the caller owns; no package variable is read when Register calls this.
	return []string{".ndjson", ".jsonl"}
}

// Marshal encodes a slice v as NDJSON bytes. Pre-encoded raw payloads
// (`[]json.RawMessage` or `[][]byte` — the exact shape the promotion
// path in pkg/v1/data/codec/promote.go produces, and the natural shape for
// callers proxying already-JSON records) take a fast-path that bypasses
// the per-element stdjson.Marshal reflect walk.
func (*ndjsonCodec) Marshal(v any) (encoded []byte, err error) {
	//: pre-encoded fast-path — promotion + proxy callers hit this.
	if out, ok := marshalRawSliceTo(nil, v); ok {
		//: bytes are caller-owned now.
		return out, nil
	}
	//: resolve v to a reflect.Value that is a slice or array; pre-encoded
	//: rows stay JSON on the slow path, compacted.
	slice, ok := asSlice(asRawMessages(v))
	//: shape-the-input rejection.
	if !ok {
		//: loud failure — caller passed a non-slice.
		return nil, errs.Wrap(nil, errs.WrapParams{
			Code:    corendjson.CodeNDJSONValueInvalid,
			Reason:  "VALUE_INVALID",
			Public:  "NDJSON codec requires a slice value",
			Private: "service/data/codec/ndjson.Marshal: argument is not a slice",
		})
	}
	//: rent an already-Reset buffer from the shared codec pool.
	buf := scratch.AcquireBuffer()
	//: encode every slice element into the pooled buffer.
	n := slice.Len()
	//: closure pulls one element at a time — keeps the helper unaware
	//: of reflect.Value's concrete type so the linter's API-MINIF rule
	//: doesn't fire on a domain-specific exported helper.
	if merr := encodeSliceInto(buf, n, func(i int) any { return elemForMarshal(slice, i) }); merr != nil {
		//: error path: pool the buffer back with cap-discard semantics.
		scratch.ReleaseBuffer(buf)
		//: wrap the stdlib error for reason-based matching.
		return nil, errs.Wrap(merr, errs.WrapParams{
			Code:    corendjson.CodeNDJSONMarshalFailed,
			Reason:  "MARSHAL_FAILED",
			Public:  "NDJSON encoding failed",
			Private: "service/data/codec/ndjson.Marshal: encoding/json returned an error",
		})
	}
	//: detach the bytes. Two release paths trade memory differently:
	//: cap <= threshold → clone + repool (clone is cheap, future calls
	//: reuse the buffer); cap > threshold → orphan the buffer untouched
	//: (the slice header IS the caller's bytes — no extra copy on the
	//: large path, GC reclaims the buffer next cycle).
	out := scratch.DetachBuffer(buf)
	//: hand back the detached bytes.
	return out, nil
}

// encodeSliceInto writes each record and its '\n' to w. The getElem
// closure produces one any-typed element at a time so the helper stays free
// of reflect.Value at the API boundary. Stops at the first per-record
// failure, returning the raw error so the caller can wrap it.
func encodeSliceInto(w io.Writer, n int, getElem func(int) any) error {
	//: record-by-record: each record's line, then its terminator.
	for i := range n {
		//: surface the raw error to the caller for wrapping.
		if merr := encodeRecordTo(w, getElem(i)); merr != nil {
			//: caller's responsibility to wrap and release the buffer.
			return merr
		}
		//: the line's end.
		if _, werr := io.WriteString(w, "\n"); werr != nil {
			//: same contract as a record's failure.
			return werr
		}
	}
	//: every record written successfully.
	return nil
}

// encodeRecordTo writes one record's JSON to w: json/v2's MarshalWrite under
// the v1 options — the bytes encoding/json.Marshal writes, compact and
// HTML-escaped, through the engine's pooled encoder, with no slice handed
// back per record (#893).
func encodeRecordTo(w io.Writer, v any) error {
	//: v1 semantics, by name.
	return jsonv2.MarshalWrite(w, v, stdjson.DefaultOptionsV1())
}

// marshalRawSliceTo writes a pre-encoded slice (one of []json.RawMessage
// or [][]byte) into dst as NDJSON. Returns (dst', true) on success;
// (nil, false) when v isn't a recognised raw shape OR any element
// contains an embedded '\n' (which would shred the line-delimited
// invariant, so falling back to the stdjson path is the safe choice).
// Used by both Marshal (dst=nil) and Append (dst=caller buffer).
func marshalRawSliceTo(dst []byte, v any) (encoded []byte, ok bool) {
	//: dispatch on concrete pre-encoded shapes only — anything else
	//: falls through so the caller runs the reflect-based slow path.
	switch rows := v.(type) {
	//: []json.RawMessage is the promotion-path canonical shape.
	case []stdjson.RawMessage:
		//: hand the bytes off via the shared writer.
		return appendNDJSONRaw(dst, rawMessageView(rows))
	//: [][]byte covers proxy callers handing pre-encoded JSON bytes.
	case [][]byte:
		//: hand the bytes off via the shared writer.
		return appendNDJSONRaw(dst, rows)
	}
	//: no recognised raw shape — caller falls back.
	return nil, false
}

// rawMessageView re-types a []json.RawMessage as [][]byte with a
// zero-copy unsafe pointer-cast. stdjson.RawMessage is defined as
// `type RawMessage []byte` upstream, so the slice headers are
// bit-identical at the runtime representation level — the cast
// just reinterprets the same memory through a different element
// type. Saves the make([][]byte, len(rows)) allocation + the N
// per-element header copies the safe loop used to pay.
//
// Lifetime safety: the returned view aliases the caller's rows
// slice. appendNDJSONRaw consumes the view synchronously and never
// retains the slice header beyond its own stack frame.
func rawMessageView(rows []stdjson.RawMessage) [][]byte {
	//: bit-identical layout — both are slice-of-slice with the same
	//: element-slice header (ptr, len, cap). The cast preserves
	//: every element's backing storage by reference.
	return *(*[][]byte)(unsafe.Pointer(&rows))
}

// asRawMessages re-types pre-encoded [][]byte rows as []json.RawMessage
// for the slow path, and returns any other v as it is. A row the fast path
// refused — one carrying a '\n', any pretty-printed document — reaches
// encoding/json, which writes a []byte as a base64 STRING but a RawMessage
// as the JSON it holds, validated and compacted onto one line. Without the
// re-typing the output's format changed with the rows' content (#462).
func asRawMessages(v any) any {
	//: only the [][]byte shape needs it, given or pointed to — asSlice takes
	//: both; []json.RawMessage already is JSON.
	switch rows := v.(type) {
	//: the rows themselves.
	case [][]byte:
		//: the reverse of rawMessageView: the same bit-identical layout.
		return *(*[]stdjson.RawMessage)(unsafe.Pointer(&rows))
	//: a non-nil pointer to them; a nil one is asSlice's to refuse.
	case *[][]byte:
		//: nil stays nil, and VALUE_INVALID.
		if rows == nil {
			//: unchanged.
			return v
		}
		//: the rows it points to, re-typed.
		return *(*[]stdjson.RawMessage)(unsafe.Pointer(rows))
	}
	//: anything else, unchanged.
	return v
}

// appendNDJSONRaw appends rows + '\n' separators onto dst. Refuses any
// row carrying an embedded '\n' (returns ok=false) so the slow path
// can re-encode it via json.Marshal (which always emits compact JSON
// with escaped newlines).
func appendNDJSONRaw(dst []byte, rows [][]byte) (appended []byte, ok bool) {
	//: pre-grow dst by exactly the total bytes we'll write.
	total := len(rows)
	//: sum payload bytes per row (separator count already in total).
	for _, r := range rows {
		//: cumulative payload size.
		total += len(r)
	}
	//: capacity reservation kills the geometric grow cascade.
	dst = slices.Grow(dst, total)
	//: per-row write with embedded-newline validation.
	for _, r := range rows {
		//: bytes.IndexByte is SIMD on amd64/arm64 — cheap rejection.
		if bytes.IndexByte(r, '\n') >= 0 {
			//: caller falls back; we don't touch dst on failure.
			return nil, false
		}
		//: append the payload + the line separator.
		dst = append(dst, r...)
		dst = append(dst, '\n')
	}
	//: hand back the populated buffer.
	return dst, true
}

// Unmarshal parses NDJSON data into v, which must be a pointer to a slice.
func (*ndjsonCodec) Unmarshal(data []byte, v any) error {
	//: a nil or non-pointer target is the caller's error, refused first (#1101).
	if terr := codec.CheckTarget(v); terr != nil {
		return terr
	}
	//: target must be a pointer to a slice.
	slicePtr, ok := asSlicePointer(v)
	//: shape-the-target rejection.
	if !ok {
		//: loud failure — caller passed a non-slice pointer.
		return errs.Wrap(nil, errs.WrapParams{
			Code:    corendjson.CodeNDJSONValueInvalid,
			Reason:  "VALUE_INVALID",
			Public:  "NDJSON codec requires a slice pointer target",
			Private: "service/data/codec/ndjson.Unmarshal: target is not a pointer to a slice",
		})
	}
	//: decode into a fresh slice we can then publish through the pointer.
	result, derr := decodeLines(data, slicePtr.Type().Elem())
	//: surface any decode / scan failure.
	if derr != nil {
		//: cause is already wrapped by decodeLines.
		return derr
	}
	//: publish the accumulated slice through the caller's pointer.
	slicePtr.Elem().Set(result)
	//: nothing to wrap.
	return nil
}

// decodeLines walks data line-by-line and decodes each non-empty line
// in place into a slice of sliceType. Avoids bufio.Scanner (which would copy
// each line into its internal buffer) by indexing on '\n' directly into the
// input slice — every produced sub-slice aliases data so no per-line copy
// occurs before encoding/json reads it. The slice is sized by the records the
// input holds — its non-blank lines — reserved up to maxReservedRecords at
// first and grown geometrically past it (#1098), so blank lines cost nothing
// and a refusal at the first line reserves no slot per line.
func decodeLines(data []byte, sliceType reflect.Type) (result reflect.Value, err error) {
	//: the records the input can hold: one per non-blank line.
	recordCount := countNDJSONRecords(data)
	//: full-length slice so each record decodes in place into its own slot
	//: — this drops the per-record reflect.New element allocation and the
	//: reflect.Append element copy. At most maxReservedRecords up front.
	out := reflect.MakeSlice(sliceType, min(recordCount, maxReservedRecords), min(recordCount, maxReservedRecords))
	//: decoded-record cursor.
	decoded := 0
	//: walk every '\n'-terminated chunk of data without copying.
	cursor := 0
	//: loop drains the input cursor-by-cursor; bytes.IndexByte is SIMD-fast.
	for cursor < len(data) {
		//: the next line, and the cursor past its terminator.
		var line []byte
		line, cursor = nextLine(data, cursor)
		//: enforce the per-record cap; bigger records likely mean corruption.
		if len(line) > scannerMaxCapacity {
			//: the stream decoder's refusal, the family's SIZE_EXCEEDED (#894):
			//: one record past the cap reads the same both ways.
			return reflect.Value{}, sizeExceeded(len(line))
		}
		//: trim only after the size check so a giant whitespace line still trips it.
		line = bytes.TrimSpace(line)
		//: skip empty / whitespace-only lines (de-facto NDJSON dialect).
		if len(line) == 0 {
			//: nothing to decode on this iteration.
			continue
		}
		//: every reserved slot is filled: grow by records actually decoded.
		if decoded == out.Len() {
			//: double, never past the records the input can hold.
			out = growSlots(out, recordCount)
		}
		//: decode directly into the slot — slice elements obtained via Index
		//: are addressable, so .Addr() yields a settable pointer with no
		//: per-record reflect.New allocation.
		if uerr := decodeRecord(line, out.Index(decoded).Addr().Interface()); uerr != nil {
			//: wrap the stdlib error for reason-based matching.
			return reflect.Value{}, errs.Wrap(uerr, errs.WrapParams{
				Code:    corendjson.CodeNDJSONUnmarshalFailed,
				Reason:  "UNMARSHAL_FAILED",
				Public:  "NDJSON decoding failed",
				Private: "service/data/codec/ndjson.Unmarshal: encoding/json returned an error",
			})
		}
		//: advance the decoded-record cursor past the filled slot.
		decoded++
	}
	//: re-slice to the decoded count.
	return out.Slice(0, decoded), nil
}

// nextLine returns the line starting at cursor, without its '\n', and the
// cursor past the terminator — or past the end for a last line without one.
func nextLine(data []byte, cursor int) (line []byte, next int) {
	//: locate the next newline; -1 means this is the trailing line.
	nlOffset := bytes.IndexByte(data[cursor:], '\n')
	//: no trailing newline — the remainder is the final record.
	if nlOffset < 0 {
		//: the rest of the input, and the end.
		return data[cursor:], len(data)
	}
	//: the bytes before '\n'; the cursor advances past it.
	return data[cursor : cursor+nlOffset], cursor + nlOffset + 1
}

// growSlots returns out with its slots doubled — at least one, never more
// than limit, the records the input can hold — and its records copied over.
func growSlots(out reflect.Value, limit int) reflect.Value {
	//: geometric growth, bounded by the record count.
	n := min(max(2*out.Len(), 1), limit)
	//: the new slots, then the decoded records moved into them.
	grown := reflect.MakeSlice(out.Type(), n, n)
	reflect.Copy(grown, out)
	//: the caller decodes into the next free slot.
	return grown
}

// countNDJSONRecords counts the records data can hold: its non-blank lines,
// blank meaning what decodeLines skips — empty once bytes.TrimSpace has run.
// An exact count on a successful decode; never more slots than lines that
// carry a byte to decode (#1098: a newline count reserved a slot for every
// blank line).
func countNDJSONRecords(data []byte) int {
	//: counted line by line.
	count := 0
	//: the same split decodeLines walks.
	for cursor := 0; cursor < len(data); {
		//: the next line and the cursor past it.
		var line []byte
		line, cursor = nextLine(data, cursor)
		//: a line with something but whitespace is a record.
		if len(bytes.TrimSpace(line)) > 0 {
			count++
		}
	}
	//: caller uses this as the slice bound.
	return count
}

// Append encodes the slice v as NDJSON and appends the bytes to dst.
// Implements the optional codec.Appender interface so hot-path callers
// can stream records into a recycled buffer (one '\n'-terminated line per
// element). Shares the same pre-encoded fast-path as Marshal.
func (*ndjsonCodec) Append(dst []byte, v any) (appended []byte, err error) {
	//: pre-encoded fast-path — see Marshal for the same dispatch.
	if out, ok := marshalRawSliceTo(dst, v); ok {
		//: bytes appended in place; caller owns the buffer.
		return out, nil
	}
	//: resolve v to a reflect.Value that is a slice or array; pre-encoded
	//: rows stay JSON on the slow path, compacted.
	slice, ok := asSlice(asRawMessages(v))
	//: shape-the-input rejection — same sentinel as Marshal for parity.
	if !ok {
		//: leave dst untouched and surface the documented sentinel.
		return dst, errs.Wrap(nil, errs.WrapParams{
			Code:    corendjson.CodeNDJSONValueInvalid,
			Reason:  "VALUE_INVALID",
			Public:  "NDJSON codec requires a slice value",
			Private: "service/data/codec/ndjson.Append: argument is not a slice",
		})
	}
	//: snapshot dst's prior length so a mid-slice failure can roll back and
	//: honour the Appender contract's "return prior contents on error" rule.
	origLen := len(dst)
	//: the records are encoded straight onto dst through one encoder — the
	//: same loop as Marshal, so the two cannot drift apart.
	out := bytes.NewBuffer(dst)
	//: one '\n'-terminated line per element, appended in place.
	if merr := encodeSliceInto(out, slice.Len(), func(i int) any { return elemForMarshal(slice, i) }); merr != nil {
		//: wrap the stdlib error for reason-based matching; slice off any
		//: partially-written records so callers never see a torn buffer.
		return dst[:origLen], errs.Wrap(merr, errs.WrapParams{
			Code:    corendjson.CodeNDJSONMarshalFailed,
			Reason:  "MARSHAL_FAILED",
			Public:  "NDJSON encoding failed",
			Private: "service/data/codec/ndjson.Append: encoding/json returned an error",
		})
	}
	//: hand back the (possibly re-allocated) buffer.
	return out.Bytes(), nil
}

// elemForMarshal hands element i of slice to encoding/json in the form that
// costs the fewest allocations AND matches what the stdlib itself emits for
// that element inside a JSON array.
//
// It returns a POINTER to the element whenever the element is addressable
// (always true for a slice; true for an array only when the array value is
// itself addressable, i.e. reached through a pointer). Two independent reasons,
// both measured:
//
//   - Allocation. Since Go 1.27 `encoding/json` is the json/v2 implementation
//     (GOEXPERIMENT=jsonv2 joined the baseline in internal/buildcfg/exp.go), and
//     json/v2's marshalEncode shallow-copies any NON-pointer argument through
//     reflect.New to obtain an addressable value — "It is beneficial to
//     performance to always pass pointers to avoid this", says the stdlib
//     comment at encoding/json/v2/arshal.go. Handing it a pointer skips that
//     copy. Boxing a pointer into `any` is also free, where boxing a multi-word
//     struct is not. Measured over the 3-record budget batch: 12 -> 6 allocs on
//     go1.27.0, 9 -> 6 on go1.26.8 — i.e. the figure stops depending on the
//     toolchain at all.
//
//   - Correctness. reflect.Value.Interface() strips addressability, so a
//     MarshalJSON/MarshalText declared on *T was silently NOT called for a
//     []T record, even though stdjson.Marshal of the whole []T does call it.
//     ndjson emitted {"v":1} where the stdlib emits "PTR-JSON". Passing the
//     address restores parity. Pinned by TestStdlibSliceParity, and measured
//     identical on go1.26.8 and go1.27.0 — this divergence was ndjson's own,
//     not a toolchain behaviour change.
//
// The non-addressable fallback (a bare [N]T array value) keeps the old
// by-value form, which is the only thing reflect permits there.
func elemForMarshal(slice reflect.Value, i int) any {
	//: element view; addressability is a flag on the Value, so the check
	//: below is a bit test, not a reflect walk.
	elem := slice.Index(i)
	//: two by-value cases, both measured on the 3-element batch:
	//:   - interface element ([]any): Interface() hands back the dynamic value
	//:     with no boxing allocation at all, so the address form buys nothing
	//:     and costs json/v2 one extra indirection — 8 -> 9 allocs if taken.
	//:   - bare array value ([N]T passed by value): its elements are not
	//:     addressable, so there is nothing to take the address of.
	if elem.Kind() == reflect.Interface || !elem.CanAddr() {
		//: by-value form, as before the fix.
		return elem.Interface()
	}
	//: pointer form: no reflect.New inside json/v2, no boxing allocation,
	//: and pointer-receiver marshalers become reachable.
	return elem.Addr().Interface()
}

// asSlice reports whether v resolves to a slice or array reflect.Value.
func asSlice(v any) (slice reflect.Value, ok bool) {
	//: obtain the reflect.Value; pointers get dereferenced once.
	rv := reflect.ValueOf(v)
	//: drill through a single pointer indirection, rejecting nil pointers.
	if rv.Kind() == reflect.Pointer {
		//: nil pointer cannot carry a slice — reject to avoid a panic.
		if rv.IsNil() {
			//: caller must pass a non-nil pointer or the value directly.
			return reflect.Value{}, false
		}
		//: dereference once.
		rv = rv.Elem()
	}
	//: accept both slices and fixed-length arrays.
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		//: caller gets the drilled-down value.
		return rv, true
	}
	//: anything else is a programming error for this codec.
	return reflect.Value{}, false
}

// asSlicePointer reports whether v is a non-nil *[]T.
func asSlicePointer(v any) (ptr reflect.Value, ok bool) {
	//: obtain the reflect.Value without dereferencing.
	rv := reflect.ValueOf(v)
	//: reject anything that is not a non-nil pointer to a slice in one guard.
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Slice {
		//: single-shot rejection — target must be addressable and settable.
		return reflect.Value{}, false
	}
	//: caller gets the pointer to drive Set on the pointee.
	return rv, true
}

// decodeRecord decodes one line into ptr, a pointer to the record's slot:
// json/v2 under the v1 options, what encoding/json.Unmarshal reads (#893).
func decodeRecord(line []byte, ptr any) error {
	//: the v1 semantics, record by record.
	return jsonv2.Unmarshal(line, ptr, stdjson.DefaultOptionsV1())
}
