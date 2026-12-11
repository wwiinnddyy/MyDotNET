package uibridge

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/wwiinnddyy/MyDotNET/internal/abi"
)

const (
	eventClick        byte = 1
	eventChangeString byte = 2
	eventChangeBool   byte = 3
	eventChangeFloat  byte = 4
	eventChangeInt    byte = 5
)

// SlotRenderer renders a native Go mygo/ui component mounted inside a C# GoSlot.
type SlotRenderer func(c *ui.Context, props string)

// Go-hosted local form states (preserves 0-latency typing/IME and smooth dragging).
type textState struct{ val, lastCS string }
type boolState struct{ val, lastCS bool }
type floatState struct{ val, lastCS float32 }
type intState struct{ val, lastCS int }

// Bridge replays C# Command Buffers onto MyGo Native GPU UI and returns events to .NET.
type Bridge struct {
	host *abi.Host

	mu      sync.RWMutex
	slots   map[string]SlotRenderer
	cached  map[uint32][]byte
	lastCtx *ui.Context

	// Per-widget local state tables keyed by stable key / path
	textStates  map[string]*textState
	boolStates  map[string]*boolState
	floatStates map[string]*floatState
	intStates   map[string]*intState
	nodeSeq     int
}

func NewBridge(host *abi.Host) *Bridge {
	b := &Bridge{
		host:        host,
		slots:       make(map[string]SlotRenderer),
		cached:      make(map[uint32][]byte),
		textStates:  make(map[string]*textState),
		boolStates:  make(map[string]*boolState),
		floatStates: make(map[string]*floatState),
		intStates:   make(map[string]*intState),
	}
	host.SetInvalidateHandler(func() {
		b.mu.RLock()
		c := b.lastCtx
		b.mu.RUnlock()
		if c != nil {
			c.Invalidate()
		}
	})
	return b
}

// RegisterGoSlot registers a native Go UI component that C# can embed via `new GoSlot(name, props)`.
func (b *Bridge) RegisterGoSlot(name string, fn SlotRenderer) {
	b.mu.Lock()
	b.slots[name] = fn
	b.mu.Unlock()
}

// View returns a *ui.Content ready to be passed directly to mygo.WindowOptions.Content.
func (b *Bridge) View(viewID uint32) *ui.Content {
	return ui.View(func(c *ui.Context) {
		b.RenderView(c, viewID)
	})
}

// RenderView mounts and replays a C# ViewComponent inside any Go mygo/ui view.
func (b *Bridge) RenderView(c *ui.Context, viewID uint32) {
	b.mu.Lock()
	b.lastCtx = c
	prev := b.cached[viewID]
	b.mu.Unlock()

	buf, rebuilt, err := b.host.Render(viewID, prev == nil)
	if err != nil {
		ui.Text(c, "MyDotNET Render Error: "+err.Error())
		return
	}
	if rebuilt {
		b.mu.Lock()
		b.cached[viewID] = buf
		b.mu.Unlock()
		prev = buf
	}
	if len(prev) == 0 {
		return
	}

	b.nodeSeq = 0
	r := &cmdReader{buf: prev}
	var events []byte
	b.replayNode(c, r, &events)

	if len(events) > 0 {
		_ = b.host.DispatchEvents(viewID, events)
		c.Invalidate()
	}
}

func (b *Bridge) replayChildren(c *ui.Context, r *cmdReader, events *[]byte) {
	for r.hasMore() && r.peekU16() != opEndChildren {
		b.replayNode(c, r, events)
	}
	if r.hasMore() {
		r.readU16() // consume opEndChildren
	}
}

func (b *Bridge) replayNode(c *ui.Context, r *cmdReader, events *[]byte) {
	if !r.hasMore() {
		return
	}
	op := r.readU16()
	if op == opEndChildren {
		return
	}

	b.nodeSeq++
	key := r.readString()
	stateKey := key
	if stateKey == "" {
		stateKey = fmt.Sprintf("__auto_%d_%d", op, b.nodeSeq)
	}

	eventFlags := r.readByte()
	hasClick := (eventFlags & 1) != 0
	changeKind := eventFlags >> 1
	hasChange := changeKind != 0

	var clickHandlerID, changeHandlerID uint32
	if hasClick {
		clickHandlerID = r.readU32()
	}
	if hasChange {
		changeHandlerID = r.readU32()
	}

	// Capture framed modifier sub-slice (zero-copy) and apply after widget creation
	modCount := int(r.readU16())
	modByteLen := int(r.readI32())
	var modSlice []byte
	if modByteLen > 0 {
		modSlice = r.buf[r.pos : r.pos+modByteLen]
		r.pos += modByteLen
	}

	applyMods := func(el ui.Element) ui.Element {
		if modCount == 0 || len(modSlice) == 0 {
			return el
		}
		mr := &cmdReader{buf: modSlice}
		for i := 0; i < modCount && mr.hasMore(); i++ {
			modOp := mr.readU16()
			el = applyGeneratedModifier(el, modOp, mr)
		}
		return el
	}

	nodeCtx := c
	if key != "" {
		nodeCtx = c.Key(key)
	}

	if op == opGoSlot {
		slotName := r.readString()
		props := r.readString()
		b.mu.RLock()
		slotFn := b.slots[slotName]
		b.mu.RUnlock()
		if slotFn != nil {
			slotFn(nodeCtx, props)
		}
		return
	}

	el, ok := b.replayGeneratedWidget(op, c, nodeCtx, stateKey, changeKind, changeHandlerID, hasChange, r, applyMods, events)
	if ok && hasClick && el.Clicked() {
		appendClickEvent(events, clickHandlerID)
	}
}

func (b *Bridge) syncTextState(key, csVal string) *textState {
	st, ok := b.textStates[key]
	if !ok {
		st = &textState{val: csVal, lastCS: csVal}
		b.textStates[key] = st
		return st
	}
	if csVal != st.lastCS {
		st.val = csVal
		st.lastCS = csVal
	}
	return st
}

func (b *Bridge) syncBoolState(key string, csVal bool) *boolState {
	st, ok := b.boolStates[key]
	if !ok {
		st = &boolState{val: csVal, lastCS: csVal}
		b.boolStates[key] = st
		return st
	}
	if csVal != st.lastCS {
		st.val = csVal
		st.lastCS = csVal
	}
	return st
}

func (b *Bridge) syncFloatState(key string, csVal float32) *floatState {
	st, ok := b.floatStates[key]
	if !ok {
		st = &floatState{val: csVal, lastCS: csVal}
		b.floatStates[key] = st
		return st
	}
	if csVal != st.lastCS {
		st.val = csVal
		st.lastCS = csVal
	}
	return st
}

func (b *Bridge) syncIntState(key string, csVal int) *intState {
	st, ok := b.intStates[key]
	if !ok {
		st = &intState{val: csVal, lastCS: csVal}
		b.intStates[key] = st
		return st
	}
	if csVal != st.lastCS {
		st.val = csVal
		st.lastCS = csVal
	}
	return st
}

func unpackColor(v uint32) ui.Color {
	return ui.Color{
		R: byte(v & 0xFF),
		G: byte((v >> 8) & 0xFF),
		B: byte((v >> 16) & 0xFF),
		A: byte((v >> 24) & 0xFF),
	}
}

func appendClickEvent(events *[]byte, handlerID uint32) {
	var rec [5]byte
	rec[0] = eventClick
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	*events = append(*events, rec[:]...)
}

func appendStringEvent(events *[]byte, handlerID uint32, s string) {
	var hdr [9]byte
	hdr[0] = eventChangeString
	binary.LittleEndian.PutUint32(hdr[1:5], handlerID)
	binary.LittleEndian.PutUint32(hdr[5:9], uint32(len(s)))
	*events = append(*events, hdr[:]...)
	*events = append(*events, s...)
}

func appendBoolEvent(events *[]byte, handlerID uint32, v bool) {
	var rec [6]byte
	rec[0] = eventChangeBool
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	if v {
		rec[5] = 1
	}
	*events = append(*events, rec[:]...)
}

func appendFloatEvent(events *[]byte, handlerID uint32, v float32) {
	var rec [9]byte
	rec[0] = eventChangeFloat
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	binary.LittleEndian.PutUint32(rec[5:9], math.Float32bits(v))
	*events = append(*events, rec[:]...)
}

func appendIntEvent(events *[]byte, handlerID uint32, v int) {
	var rec [9]byte
	rec[0] = eventChangeInt
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	binary.LittleEndian.PutUint32(rec[5:9], uint32(int32(v)))
	*events = append(*events, rec[:]...)
}

type cmdReader struct {
	buf []byte
	pos int
}

func (r *cmdReader) hasMore() bool { return r.pos < len(r.buf) }
func (r *cmdReader) peekU16() uint16 {
	return binary.LittleEndian.Uint16(r.buf[r.pos : r.pos+2])
}
func (r *cmdReader) readByte() byte { b := r.buf[r.pos]; r.pos++; return b }
func (r *cmdReader) readU16() uint16 {
	v := binary.LittleEndian.Uint16(r.buf[r.pos : r.pos+2])
	r.pos += 2
	return v
}
func (r *cmdReader) readU32() uint32 {
	v := binary.LittleEndian.Uint32(r.buf[r.pos : r.pos+4])
	r.pos += 4
	return v
}
func (r *cmdReader) readI32() int32 { return int32(r.readU32()) }
func (r *cmdReader) readF32() float32 {
	return math.Float32frombits(r.readU32())
}
func (r *cmdReader) readString() string {
	n := int(r.readI32())
	if n <= 0 {
		return ""
	}
	s := string(r.buf[r.pos : r.pos+n])
	r.pos += n
	return s
}
func (r *cmdReader) readStringSlice() []string {
	n := int(r.readI32())
	if n <= 0 {
		return nil
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = r.readString()
	}
	return out
}
