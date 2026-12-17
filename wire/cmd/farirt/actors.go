//go:build cgo

package main

/*
#include <stdint.h>
#include <stdlib.h>

// A callback gets a fresh, pointer-free pair of v0 records, or a v2 record pair
// whose symbol buffers are C-heap allocations managed by the bridge. No worker
// borrows the startup handle. Keep layouts in sync with compiler/actors.rs.
typedef struct {
    double confidence;
    int count, observations, decisions, previousCount;
    uint16_t tokens[256], observation[15], decision[15], previous[256];
    uint8_t role[65], kind[6], from[65], to[65];
} fari_actor_input;

typedef struct {
    int line, count;
    uint16_t tokens[256];
    uint8_t kind[6];
} fari_actor_output;

typedef struct {
    double confidence;
    int count, observations, decisions, previousCount, index;
    const uint16_t *tokens;
    const uint16_t *previous;
    uint16_t observation[15], decision[15];
    uint8_t role[65], kind[6], from[65], to[65];
} fari_actor_input_v2;

typedef struct {
    int line, count, cap;
    uint16_t *tokens;
    uint8_t kind[6];
} fari_actor_output_v2;

typedef int (*fari_actor_start)(uintptr_t);
typedef int (*fari_actor_receive)(const fari_actor_input *, fari_actor_output *);
typedef int (*fari_actor_receive_v2)(const fari_actor_input_v2 *, fari_actor_output_v2 *);
int call_actor_start(fari_actor_start, uintptr_t);
int call_actor_receive(fari_actor_receive, const fari_actor_input *, fari_actor_output *);
int call_actor_receive_v2(fari_actor_receive_v2, const fari_actor_input_v2 *, fari_actor_output_v2 *);
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"runtime/cgo"
	"slices"
	"time"
	"unsafe"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/stage"
)

// Only the synchronous start callback can invoke spawn, send, await, and tally.
// Keep its first failure even if the caller continues after an error.
type actorExecution struct {
	script  *actor.Script
	lim     limits.Limits
	tallies map[string]actor.Tally
	err     error
}

func (e *actorExecution) status(err error) C.int {
	if err != nil {
		e.err = err
		return -1
	}
	return 0
}

// A stale or unrelated handle is an ABI error. Do not unwind through C.
func actorHandle(h C.uintptr_t) (e *actorExecution) {
	defer func() {
		if recover() != nil {
			e = nil
		}
	}()
	e, _ = cgo.Handle(h).Value().(*actorExecution)
	if e != nil && e.err != nil {
		return nil
	}
	return e
}

func (e *actorExecution) frameLimit() int {
	if e.lim.FrameSymbols > 0 {
		return e.lim.FrameSymbols
	}
	return limits.V0.FrameSymbols
}

//export FariActorSetSource
func FariActorSetSource(h C.uintptr_t, data *C.char, size C.size_t) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if data == nil || size == 0 || size > C.size_t(e.lim.SourceBytes) {
		return e.status(errors.New("invalid native actor source length"))
	}
	return e.status(e.script.SetSource(C.GoStringN(data, C.int(size))))
}

//export FariActorControl
func FariActorControl(h C.uintptr_t, op, name, arg *C.char, limit C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if op == nil || name == nil || arg == nil {
		return e.status(errors.New("missing native actor control"))
	}
	return e.status(e.script.Control(C.GoString(op), C.GoString(name), C.GoString(arg), int(limit)))
}

//export FariActorSpawn
func FariActorSpawn(h C.uintptr_t, name, role *C.char) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if name == nil || role == nil {
		return e.status(errors.New("missing native actor name or role"))
	}
	return e.status(e.script.Spawn(C.GoString(name), C.GoString(role)))
}

//export FariActorSpawnPool
func FariActorSpawnPool(h C.uintptr_t, name *C.char, count C.int, role *C.char) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if name == nil || role == nil {
		return e.status(errors.New("missing native actor pool name or role"))
	}
	return e.status(e.script.SpawnPool(C.GoString(name), int(count), C.GoString(role)))
}

//export FariActorSend
func FariActorSend(h C.uintptr_t, from, to, ticket, kind, source *C.char, payload *C.uint16_t, count C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if from == nil || to == nil || ticket == nil || kind == nil || source == nil {
		return e.status(errors.New("missing native actor request"))
	}
	tokens, err := symbols(payload, count, C.int(e.frameLimit()))
	if err != nil {
		return e.status(err)
	}
	// Send can outlive the Rust slice even if it enqueues immediately.
	return e.status(e.script.Send(C.GoString(from), C.GoString(to), C.GoString(ticket), C.GoString(kind), C.GoString(source), slices.Clone(tokens)))
}

//export FariActorSendGroup
func FariActorSendGroup(h C.uintptr_t, from, toPool, ticket, kind, source *C.char, payload *C.uint16_t, count C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if from == nil || toPool == nil || ticket == nil || kind == nil || source == nil {
		return e.status(errors.New("missing native actor group request"))
	}
	tokens, err := symbols(payload, count, C.int(e.frameLimit()))
	if err != nil {
		return e.status(err)
	}
	return e.status(e.script.SendGroup(C.GoString(from), C.GoString(toPool), C.GoString(ticket), C.GoString(kind), C.GoString(source), slices.Clone(tokens)))
}

func awaitTokensToBuf(tokens []uint16, dst *C.uint16_t, dstCap C.int, maxTokens int) (C.int, error) {
	if dstCap < 0 {
		return -1, errors.New("negative native output capacity")
	}
	if len(tokens) > maxTokens {
		return -1, fmt.Errorf("native actor reply exceeds %d tokens", maxTokens)
	}
	if len(tokens) > int(dstCap) {
		return -1, fmt.Errorf("native actor reply (%d tokens) exceeds output capacity %d", len(tokens), int(dstCap))
	}
	if len(tokens) > 0 {
		if dst == nil {
			return -1, errors.New("missing native actor output")
		}
		copy(unsafe.Slice((*uint16)(unsafe.Pointer(dst)), len(tokens)), tokens)
	}
	return C.int(len(tokens)), nil
}

// FariActorWait copies a verified response into the caller's 256-word buffer.
//
//export FariActorWait
func FariActorWait(h C.uintptr_t, ticket *C.char, dst *C.uint16_t) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || dst == nil {
		return e.status(errors.New("missing native actor ticket or output"))
	}
	tokens, err := e.script.Await(C.GoString(ticket))
	if err != nil {
		return e.status(err)
	}
	n, err := awaitTokensToBuf(tokens, dst, C.int(limits.V0.FrameSymbols), limits.V0.FrameSymbols)
	if err != nil {
		return e.status(err)
	}
	return n
}

// FariActorWaitV2 copies a verified response into dst up to dstCap and the active ABI frame limit.
//
//export FariActorWaitV2
func FariActorWaitV2(h C.uintptr_t, ticket *C.char, dst *C.uint16_t, dstCap C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || dstCap < 0 || (dstCap > 0 && dst == nil) {
		return e.status(errors.New("missing or invalid native actor wait output"))
	}
	tokens, err := e.script.Await(C.GoString(ticket))
	if err != nil {
		return e.status(err)
	}
	n, err := awaitTokensToBuf(tokens, dst, dstCap, e.frameLimit())
	if err != nil {
		return e.status(err)
	}
	return n
}

// FariActorAwaitGroup awaits a group ticket in mode "all", "any", or "count".
// Modes "all" and "any" copy the response word into dst (up to dstCap) and return
// its symbol count; mode "count" compares replies against target[..targetCount] and
// returns the match count. Returns -1 on error.
//
//export FariActorAwaitGroup
func FariActorAwaitGroup(h C.uintptr_t, ticket, mode *C.char, withinMs C.longlong, target *C.uint16_t, targetCount C.int, dst *C.uint16_t, dstCap C.int) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || mode == nil || withinMs < 0 {
		return e.status(errors.New("invalid native actor group await arguments"))
	}
	tname := C.GoString(ticket)
	within := time.Duration(withinMs) * time.Millisecond
	switch C.GoString(mode) {
	case "all":
		if dstCap < 0 || (dstCap > 0 && dst == nil) {
			return e.status(errors.New("invalid native actor output buffer"))
		}
		tokens, err := e.script.AwaitGroupAll(tname, within)
		if err != nil {
			return e.status(err)
		}
		n, err := awaitTokensToBuf(tokens, dst, dstCap, e.frameLimit())
		if err != nil {
			return e.status(err)
		}
		return n
	case "any":
		if dstCap < 0 || (dstCap > 0 && dst == nil) {
			return e.status(errors.New("invalid native actor output buffer"))
		}
		tokens, err := e.script.AwaitGroupAny(tname, within)
		if err != nil {
			return e.status(err)
		}
		n, err := awaitTokensToBuf(tokens, dst, dstCap, e.frameLimit())
		if err != nil {
			return e.status(err)
		}
		return n
	case "count":
		targetTokens, err := symbols(target, targetCount, C.int(e.frameLimit()))
		if err != nil {
			return e.status(err)
		}
		n, err := e.script.AwaitGroupCount(tname, targetTokens, within)
		if err != nil {
			return e.status(err)
		}
		return C.int(n)
	default:
		return e.status(fmt.Errorf("unsupported group await mode %q", C.GoString(mode)))
	}
}

// FariActorTally collects and caches the settled tally for group ticket and returns
// its substantive vote count (R - abstentions), or -1 on error.
//
//export FariActorTally
func FariActorTally(h C.uintptr_t, ticket *C.char, withinMs C.longlong) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || withinMs < 0 {
		return e.status(errors.New("invalid native actor tally arguments"))
	}
	tname := C.GoString(ticket)
	tally, err := e.script.TallyGroup(tname, time.Duration(withinMs)*time.Millisecond)
	if err != nil {
		return e.status(err)
	}
	if e.tallies == nil {
		e.tallies = make(map[string]actor.Tally)
	}
	e.tallies[tname] = tally
	return C.int(tally.Cast())
}

// FariActorTallyQuery evaluates a settled tally predicate or count for ticket:
// "cast", "replied", "members", "count_word", "quorum", "quorum_word", "majority",
// "unanimous", or "veto". Returns -1 on error.
//
//export FariActorTallyQuery
func FariActorTallyQuery(h C.uintptr_t, ticket, op *C.char, word *C.uint16_t, wordCount C.int, threshold C.uint64_t) C.longlong {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil || op == nil {
		e.status(errors.New("missing native tally query arguments"))
		return -1
	}
	tally, ok := e.tallies[C.GoString(ticket)]
	if !ok {
		e.status(fmt.Errorf("unknown or untallied group ticket %q", C.GoString(ticket)))
		return -1
	}
	needWord := false
	opName := C.GoString(op)
	switch opName {
	case "count_word", "quorum_word", "majority", "unanimous", "veto":
		needWord = true
	}
	var w []uint16
	if needWord {
		var err error
		w, err = symbols(word, wordCount, C.int(e.frameLimit()))
		if err != nil {
			e.status(err)
			return -1
		}
	}
	boolInt := func(b bool) C.longlong {
		if b {
			return 1
		}
		return 0
	}
	switch opName {
	case "cast":
		return C.longlong(tally.Cast())
	case "replied":
		return C.longlong(tally.Replied())
	case "members":
		return C.longlong(tally.Members())
	case "count_word":
		return C.longlong(tally.CountWord(w))
	case "quorum":
		return boolInt(tally.Quorum(uint64(threshold)))
	case "quorum_word":
		return boolInt(tally.QuorumWord(w, uint64(threshold)))
	case "majority":
		yes, err := tally.Majority(w, uint64(threshold))
		if err != nil {
			e.status(err)
			return -1
		}
		return boolInt(yes)
	case "unanimous":
		yes, err := tally.Unanimous(w, uint64(threshold))
		if err != nil {
			e.status(err)
			return -1
		}
		return boolInt(yes)
	case "veto":
		return boolInt(tally.Veto(w))
	default:
		e.status(fmt.Errorf("unsupported tally query %q", opName))
		return -1
	}
}

//export FariActorReplied
func FariActorReplied(h C.uintptr_t, ticket *C.char) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil {
		return e.status(errors.New("missing native actor ticket"))
	}
	n, err := e.script.Replied(C.GoString(ticket))
	if err != nil {
		return e.status(err)
	}
	return C.int(n)
}

//export FariActorMembers
func FariActorMembers(h C.uintptr_t, ticket *C.char) C.int {
	e := actorHandle(h)
	if e == nil {
		return -1
	}
	if ticket == nil {
		return e.status(errors.New("missing native actor ticket"))
	}
	n, err := e.script.Members(C.GoString(ticket))
	if err != nil {
		return e.status(err)
	}
	return C.int(n)
}

// actorText copies bounded nonempty ASCII into a zero-initialized field.
func actorText(dst []C.uint8_t, s string) bool {
	if len(s) == 0 || len(s) >= len(dst) {
		return false
	}
	for i := range len(s) {
		if s[i] == 0 || s[i] > 127 {
			return false
		}
		dst[i] = C.uint8_t(s[i])
	}
	return true
}

func actorWords(dst []C.uint16_t, tokens []uint16) bool {
	if len(tokens) > len(dst) {
		return false
	}
	return validWords(tokens) && copyWords(dst, tokens)
}

func validWords(tokens []uint16) bool {
	for _, v := range tokens {
		if v > 15 {
			return false
		}
	}
	return true
}

func copyWords(dst []C.uint16_t, tokens []uint16) bool {
	for i, v := range tokens {
		dst[i] = C.uint16_t(v)
	}
	return true
}

func cAllocUint16(tokens []uint16) *C.uint16_t {
	if len(tokens) == 0 {
		return nil
	}
	p := C.malloc(C.size_t(len(tokens)) * C.size_t(C.sizeof_uint16_t))
	if p == nil {
		return nil
	}
	dst := unsafe.Slice((*C.uint16_t)(p), len(tokens))
	copyWords(dst, tokens)
	return (*C.uint16_t)(p)
}

func parseActorReply(kindBuf []C.uint8_t, tokensPtr *C.uint16_t, count, maxCount, line C.int) (actor.Reply, error) {
	// Bound the scan even for malformed callbacks without a terminator.
	end := slices.Index(kindBuf, 0)
	if end <= 0 {
		return actor.Reply{}, errors.New("invalid native actor reply kind")
	}
	kind := C.GoStringN((*C.char)(unsafe.Pointer(&kindBuf[0])), C.int(end))
	if kind != "echo" && kind != "refer" && kind != "which" {
		return actor.Reply{}, errors.New("unsupported native actor reply kind")
	}
	tokens, err := symbols(tokensPtr, count, maxCount)
	if err != nil {
		return actor.Reply{}, err
	}
	return actor.Reply{Kind: kind, Tokens: slices.Clone(tokens), Line: int(line)}, nil
}

func nativeReceive(receive C.fari_actor_receive, m actor.Incoming) (actor.Reply, error) {
	var in C.fari_actor_input
	if !actorText(in.role[:], m.Role) || !actorText(in.kind[:], m.Kind) ||
		!actorText(in.from[:], m.From) || !actorText(in.to[:], m.To) ||
		len(m.Tokens) == 0 || !actorWords(in.tokens[:], m.Tokens) ||
		!actorWords(in.observation[:], m.Observation) || !actorWords(in.decision[:], m.Decision) ||
		!actorWords(in.previous[:], m.Previous) || !(m.Confidence >= 0 && m.Confidence <= 1) {
		return actor.Reply{}, errors.New("invalid native actor input")
	}
	in.confidence = C.double(m.Confidence)
	in.count = C.int(len(m.Tokens))
	in.observations = C.int(len(m.Observation))
	in.decisions = C.int(len(m.Decision))
	in.previousCount = C.int(len(m.Previous))
	var out C.fari_actor_output
	if status := C.call_actor_receive(receive, &in, &out); status != 0 {
		return actor.Reply{}, fmt.Errorf("native actor handler failed (status %d)", status)
	}
	return parseActorReply(out.kind[:], &out.tokens[0], out.count, C.int(limits.V0.FrameSymbols), out.line)
}

func nativeReceiveV2(receive C.fari_actor_receive_v2, lim limits.Limits, m actor.Incoming) (actor.Reply, error) {
	var in C.fari_actor_input_v2
	if !actorText(in.role[:], m.Role) || !actorText(in.kind[:], m.Kind) ||
		!actorText(in.from[:], m.From) || !actorText(in.to[:], m.To) ||
		len(m.Tokens) == 0 || len(m.Tokens) > lim.FrameSymbols || !validWords(m.Tokens) ||
		!actorWords(in.observation[:], m.Observation) || !actorWords(in.decision[:], m.Decision) ||
		len(m.Previous) > lim.FrameSymbols || !validWords(m.Previous) ||
		!(m.Confidence >= 0 && m.Confidence <= 1) || m.Index < 0 {
		return actor.Reply{}, errors.New("invalid native actor input")
	}
	inTokens := cAllocUint16(m.Tokens)
	if inTokens == nil {
		return actor.Reply{}, errors.New("out of native memory for actor input")
	}
	defer C.free(unsafe.Pointer(inTokens))
	var inPrev *C.uint16_t
	if len(m.Previous) > 0 {
		inPrev = cAllocUint16(m.Previous)
		if inPrev == nil {
			return actor.Reply{}, errors.New("out of native memory for actor previous input")
		}
		defer C.free(unsafe.Pointer(inPrev))
	}
	outCap := lim.FrameSymbols
	outTokens := C.calloc(C.size_t(outCap), C.size_t(C.sizeof_uint16_t))
	if outTokens == nil {
		return actor.Reply{}, errors.New("out of native memory for actor output")
	}
	defer C.free(outTokens)

	in.confidence = C.double(m.Confidence)
	in.count = C.int(len(m.Tokens))
	in.observations = C.int(len(m.Observation))
	in.decisions = C.int(len(m.Decision))
	in.previousCount = C.int(len(m.Previous))
	in.index = C.int(m.Index)
	in.tokens = inTokens
	in.previous = inPrev

	out := C.fari_actor_output_v2{
		cap:    C.int(outCap),
		tokens: (*C.uint16_t)(outTokens),
	}
	if status := C.call_actor_receive_v2(receive, &in, &out); status != 0 {
		return actor.Reply{}, fmt.Errorf("native actor handler failed (status %d)", status)
	}
	if out.cap != C.int(outCap) || out.tokens != (*C.uint16_t)(outTokens) || out.count < 0 || out.count > out.cap {
		return actor.Reply{}, errors.New("invalid native actor output buffer")
	}
	return parseActorReply(out.kind[:], out.tokens, out.count, C.int(outCap), out.line)
}

func fariActorsRun(args []string, digest, memory string, retain int, lim limits.Limits, v1 bool, start C.fari_actor_start, handle func(actor.Incoming) (actor.Reply, error)) C.int {
	program := func(s *actor.Script) error {
		e := &actorExecution{script: s, lim: lim}
		h := cgo.NewHandle(e)
		defer h.Delete()
		ret := C.call_actor_start(start, C.uintptr_t(h))
		if e.err != nil {
			return e.err
		}
		if ret != 0 {
			return fmt.Errorf("native actor program failed (status %d)", ret)
		}
		return nil
	}
	execFn := actor.Execute
	if v1 {
		execFn = actor.ExecuteV1
	}
	return C.int(stage.ExitCode(os.Stderr, execFn(args, os.Stdout, os.Stderr, digest, memory, retain, program, handle)))
}

// FariActors borrows C strings and two function pointers for one synchronous
// execution. Execute joins workers before the callback pointers expire.
//
//export FariActors
func FariActors(argc C.int, argv **C.char, digest, memory *C.char, retain C.int, start C.fari_actor_start, receive C.fari_actor_receive, inputSize, outputSize C.size_t) C.int {
	status := func(err error) C.int { return C.int(stage.ExitCode(os.Stderr, err)) }
	if digest == nil || memory == nil || start == nil || receive == nil ||
		inputSize != C.sizeof_fari_actor_input || outputSize != C.sizeof_fari_actor_output {
		return status(errors.New("invalid native actor invocation or ABI layout"))
	}
	args, err := cArgs(argc, argv)
	if err != nil {
		return status(err)
	}
	handle := func(m actor.Incoming) (actor.Reply, error) { return nativeReceive(receive, m) }
	return fariActorsRun(args, C.GoString(digest), C.GoString(memory), int(retain), limits.V0, false, start, handle)
}

// FariActorsV2 runs one native actor program with ABI version 0 or 1 and pointer+length
// v2 callback structs validated against inputSize and outputSize.
//
//export FariActorsV2
func FariActorsV2(argc C.int, argv **C.char, digest, memory *C.char, retain, version C.int, start C.fari_actor_start, receive C.fari_actor_receive_v2, inputSize, outputSize C.size_t) C.int {
	status := func(err error) C.int { return C.int(stage.ExitCode(os.Stderr, err)) }
	lim, err := versionLimits(version)
	if err != nil {
		return status(err)
	}
	if digest == nil || memory == nil || start == nil || receive == nil ||
		inputSize != C.sizeof_fari_actor_input_v2 || outputSize != C.sizeof_fari_actor_output_v2 {
		return status(errors.New("invalid native actor invocation or ABI layout"))
	}
	args, err := cArgs(argc, argv)
	if err != nil {
		return status(err)
	}
	handle := func(m actor.Incoming) (actor.Reply, error) { return nativeReceiveV2(receive, lim, m) }
	return fariActorsRun(args, C.GoString(digest), C.GoString(memory), int(retain), lim, version == 1, start, handle)
}

func actorV2StructSizes() (uintptr, uintptr) {
	return uintptr(C.sizeof_fari_actor_input_v2), uintptr(C.sizeof_fari_actor_output_v2)
}

func fariActorsV2LayoutCheck(version int, inSize, outSize uintptr) C.int {
	digest := C.CString("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	memory := C.CString("")
	defer C.free(unsafe.Pointer(digest))
	defer C.free(unsafe.Pointer(memory))
	return FariActorsV2(0, nil, digest, memory, 0, C.int(version), nil, nil, C.size_t(inSize), C.size_t(outSize))
}

func awaitTokensCapForTest(tokens []uint16, dstCap int, maxTokens int) (int, error) {
	var dstPtr *C.uint16_t
	var buf []C.uint16_t
	if dstCap > 0 {
		buf = make([]C.uint16_t, dstCap)
		dstPtr = &buf[0]
	}
	n, err := awaitTokensToBuf(tokens, dstPtr, C.int(dstCap), maxTokens)
	return int(n), err
}
