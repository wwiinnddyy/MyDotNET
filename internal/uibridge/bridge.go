package uibridge

import (
	"encoding/binary"
	"fmt"
	"math"
	"sync"

	"github.com/egoist/mygo/style"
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
type SlotRenderer func(props string)

type textSignalState struct {
	sig    *ui.Signal[string]
	lastCS string
}
type boolSignalState struct {
	sig    *ui.Signal[bool]
	lastCS bool
}
type floatSignalState struct {
	sig    *ui.Signal[float64]
	lastCS float64
}
type intSignalState struct {
	sig    *ui.Signal[int]
	lastCS int
}

// Bridge replays C# Command Buffers onto MyGo's reactive Native GPU UI and returns events to .NET.
type Bridge struct {
	host *abi.Host

	mu     sync.RWMutex
	slots  map[string]SlotRenderer
	cached map[uint32][]byte
	revs   map[uint32]*ui.Signal[int]

	// Per-widget Go-hosted Signals (0-latency IME typing & smooth dragging)
	textSigs  map[string]*textSignalState
	boolSigs  map[string]*boolSignalState
	floatSigs map[string]*floatSignalState
	intSigs   map[string]*intSignalState
	nodeSeq   int
}

func NewBridge(host *abi.Host) *Bridge {
	b := &Bridge{
		host:      host,
		slots:     make(map[string]SlotRenderer),
		cached:    make(map[uint32][]byte),
		revs:      make(map[uint32]*ui.Signal[int]),
		textSigs:  make(map[string]*textSignalState),
		boolSigs:  make(map[string]*boolSignalState),
		floatSigs: make(map[string]*floatSignalState),
		intSigs:   make(map[string]*intSignalState),
	}
	host.SetInvalidateHandler(func() {
		b.bumpAllRevs()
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
	return ui.View(func() {
		b.RenderView(viewID)
	})
}

// RenderView mounts a reactive C# ViewComponent inside any Go mygo/ui view.
// Static frames incur zero replay overhead thanks to ui.Dynamic + ui.Signal.
func (b *Bridge) RenderView(viewID uint32) {
	rev := b.getOrCreateRev(viewID)
	ui.Dynamic(func() {
		_ = rev.Get()
		b.replayCurrent(viewID)
	})
}

func (b *Bridge) getOrCreateRev(viewID uint32) *ui.Signal[int] {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.revs[viewID]; ok {
		return s
	}
	s := ui.NewSignal(0)
	b.revs[viewID] = s
	return s
}

func (b *Bridge) bumpRev(viewID uint32) {
	b.mu.RLock()
	s := b.revs[viewID]
	b.mu.RUnlock()
	if s != nil {
		s.Update(func(v int) int { return v + 1 })
	}
}

func (b *Bridge) bumpAllRevs() {
	b.mu.RLock()
	list := make([]*ui.Signal[int], 0, len(b.revs))
	for _, s := range b.revs {
		list = append(list, s)
	}
	b.mu.RUnlock()
	for _, s := range list {
		s.Update(func(v int) int { return v + 1 })
	}
}

func (b *Bridge) replayCurrent(viewID uint32) {
	b.mu.RLock()
	prev := b.cached[viewID]
	b.mu.RUnlock()

	buf, rebuilt, err := b.host.Render(viewID, prev == nil)
	if err != nil {
		ui.Text("MyDotNET Render Error: " + err.Error())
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
	b.replayNode(viewID, r)
}

func (b *Bridge) replayChildren(viewID uint32, r *cmdReader) {
	for r.hasMore() && r.peekU16() != opEndChildren {
		b.replayNode(viewID, r)
	}
	if r.hasMore() {
		r.readU16() // consume opEndChildren
	}
}

func (b *Bridge) replayNode(viewID uint32, r *cmdReader) {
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

	if op == opGoSlot {
		slotName := r.readString()
		props := r.readString()
		b.mu.RLock()
		slotFn := b.slots[slotName]
		b.mu.RUnlock()
		if slotFn != nil {
			slotFn(props)
		}
		return
	}

	b.replayGeneratedWidget(op, viewID, stateKey, hasClick, clickHandlerID, changeKind, changeHandlerID, hasChange, r, applyMods)
}

func (b *Bridge) emitClick(viewID, handlerID uint32) {
	var rec [5]byte
	rec[0] = eventClick
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	_ = b.host.DispatchEvents(viewID, rec[:])
	b.bumpRev(viewID)
}

func (b *Bridge) syncTextSignal(viewID uint32, key, csVal string, hasChange bool, handlerID uint32) *ui.Signal[string] {
	st, ok := b.textSigs[key]
	if !ok {
		st = &textSignalState{sig: ui.NewSignal(csVal), lastCS: csVal}
		b.textSigs[key] = st
	} else if csVal != st.lastCS {
		st.lastCS = csVal
		st.sig.Set(csVal)
	}
	if hasChange {
		sig := st.sig
		ui.Effect(func() {
			v := sig.Get()
			if v != st.lastCS {
				st.lastCS = v
				var ev []byte
				appendStringEvent(&ev, handlerID, v)
				_ = b.host.DispatchEvents(viewID, ev)
				b.bumpRev(viewID)
			}
		})
	}
	return st.sig
}

func (b *Bridge) syncBoolSignal(viewID uint32, key string, csVal bool, hasChange bool, handlerID uint32) *ui.Signal[bool] {
	st, ok := b.boolSigs[key]
	if !ok {
		st = &boolSignalState{sig: ui.NewSignal(csVal), lastCS: csVal}
		b.boolSigs[key] = st
	} else if csVal != st.lastCS {
		st.lastCS = csVal
		st.sig.Set(csVal)
	}
	if hasChange {
		sig := st.sig
		ui.Effect(func() {
			v := sig.Get()
			if v != st.lastCS {
				st.lastCS = v
				var ev []byte
				appendBoolEvent(&ev, handlerID, v)
				_ = b.host.DispatchEvents(viewID, ev)
				b.bumpRev(viewID)
			}
		})
	}
	return st.sig
}

func (b *Bridge) syncFloatSignal(viewID uint32, key string, csVal float64, hasChange bool, handlerID uint32) *ui.Signal[float64] {
	st, ok := b.floatSigs[key]
	if !ok {
		st = &floatSignalState{sig: ui.NewSignal(csVal), lastCS: csVal}
		b.floatSigs[key] = st
	} else if csVal != st.lastCS {
		st.lastCS = csVal
		st.sig.Set(csVal)
	}
	if hasChange {
		sig := st.sig
		ui.Effect(func() {
			v := sig.Get()
			if v != st.lastCS {
				st.lastCS = v
				var ev []byte
				appendFloatEvent(&ev, handlerID, float32(v))
				_ = b.host.DispatchEvents(viewID, ev)
				b.bumpRev(viewID)
			}
		})
	}
	return st.sig
}

func (b *Bridge) syncIntSignal(viewID uint32, key string, csVal int, hasChange bool, handlerID uint32) *ui.Signal[int] {
	st, ok := b.intSigs[key]
	if !ok {
		st = &intSignalState{sig: ui.NewSignal(csVal), lastCS: csVal}
		b.intSigs[key] = st
	} else if csVal != st.lastCS {
		st.lastCS = csVal
		st.sig.Set(csVal)
	}
	if hasChange {
		sig := st.sig
		ui.Effect(func() {
			v := sig.Get()
			if v != st.lastCS {
				st.lastCS = v
				var ev []byte
				appendIntEvent(&ev, handlerID, v)
				_ = b.host.DispatchEvents(viewID, ev)
				b.bumpRev(viewID)
			}
		})
	}
	return st.sig
}

func unpackColor(v uint32) style.Color {
	return style.RGBA(
		byte(v&0xFF),
		byte((v>>8)&0xFF),
		byte((v>>16)&0xFF),
		float32(byte((v>>24)&0xFF))/255.0,
	)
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
