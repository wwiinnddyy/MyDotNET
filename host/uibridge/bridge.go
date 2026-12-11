package uibridge

import (
	"encoding/binary"
	"math"
	"sync"

	"github.com/egoist/mygo/ui"
	"mydotnet/host/abi"
)

const (
	opColumn        byte = 1
	opRow           byte = 2
	opText          byte = 3
	opButton        byte = 4
	opPrimaryButton byte = 5
	opGoSlot        byte = 6
	opEndChildren   byte = 0xFF
)

const (
	flagFill        uint32 = 1 << 0
	flagCenter      uint32 = 1 << 1
	flagBold        uint32 = 1 << 2
	flagDisabled    uint32 = 1 << 3
	flagHasGap      uint32 = 1 << 4
	flagHasWidth    uint32 = 1 << 5
	flagHasHeight   uint32 = 1 << 6
	flagHasFontSize uint32 = 1 << 7
	flagHasKey      uint32 = 1 << 8
	flagHasLabel    uint32 = 1 << 9
	flagHasOnClick  uint32 = 1 << 10
)

// SlotRenderer renders a native Go mygo/ui component mounted inside a C# GoSlot.
type SlotRenderer func(c *ui.Context, props string)

// Bridge replays C# Command Buffers onto MyGo Native GPU UI and returns events to .NET.
type Bridge struct {
	host *abi.Host

	mu      sync.RWMutex
	slots   map[string]SlotRenderer
	cached  map[uint32][]byte
	lastCtx *ui.Context
}

func NewBridge(host *abi.Host) *Bridge {
	b := &Bridge{
		host:   host,
		slots:  make(map[string]SlotRenderer),
		cached: make(map[uint32][]byte),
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

	r := &cmdReader{buf: prev}
	var events []byte
	b.replayNode(c, r, &events)

	if len(events) > 0 {
		_ = b.host.DispatchEvents(viewID, events)
		c.Invalidate()
	}
}

func (b *Bridge) replayNode(c *ui.Context, r *cmdReader, events *[]byte) {
	if !r.hasMore() {
		return
	}
	op := r.readByte()
	if op == opEndChildren {
		return
	}
	flags := r.readU32()

	var gap, width, height, fontSize float32
	var key, label string
	var handlerID uint32

	if flags&flagHasGap != 0 {
		gap = r.readF32()
	}
	if flags&flagHasWidth != 0 {
		width = r.readF32()
	}
	if flags&flagHasHeight != 0 {
		height = r.readF32()
	}
	if flags&flagHasFontSize != 0 {
		fontSize = r.readF32()
	}
	if flags&flagHasKey != 0 {
		key = r.readString()
	}
	if flags&flagHasLabel != 0 {
		label = r.readString()
	}
	if flags&flagHasOnClick != 0 {
		handlerID = r.readU32()
	}

	nodeCtx := c
	if key != "" {
		nodeCtx = c.Key(key)
	}

	applyCommon := func(el ui.Element) ui.Element {
		if flags&flagFill != 0 {
			el = el.Fill()
		}
		if flags&flagCenter != 0 {
			el = el.Center()
		}
		if flags&flagBold != 0 {
			el = el.Bold()
		}
		if flags&flagDisabled != 0 {
			el = el.Disabled(true)
		}
		if flags&flagHasGap != 0 {
			el = el.Gap(gap)
		}
		if flags&flagHasWidth != 0 {
			el = el.Width(width)
		}
		if flags&flagHasHeight != 0 {
			el = el.Height(height)
		}
		if flags&flagHasFontSize != 0 {
			el = el.FontSize(fontSize)
		}
		if flags&flagHasLabel != 0 {
			el = el.Label(label)
		}
		return el
	}

	switch op {
	case opColumn:
		el := applyCommon(ui.Column(nodeCtx))
		el.Children(func() {
			for r.hasMore() && r.peekByte() != opEndChildren {
				b.replayNode(c, r, events)
			}
			if r.hasMore() {
				r.readByte() // consume opEndChildren
			}
		})
	case opRow:
		el := applyCommon(ui.Row(nodeCtx))
		el.Children(func() {
			for r.hasMore() && r.peekByte() != opEndChildren {
				b.replayNode(c, r, events)
			}
			if r.hasMore() {
				r.readByte() // consume opEndChildren
			}
		})
	case opText:
		content := r.readString()
		applyCommon(ui.Text(nodeCtx, content))
	case opButton:
		text := r.readString()
		el := applyCommon(ui.Button(nodeCtx, text))
		if flags&flagHasOnClick != 0 && el.Clicked() {
			appendClickEvent(events, handlerID)
		}
	case opPrimaryButton:
		text := r.readString()
		el := applyCommon(ui.PrimaryButton(nodeCtx, text))
		if flags&flagHasOnClick != 0 && el.Clicked() {
			appendClickEvent(events, handlerID)
		}
	case opGoSlot:
		slotName := r.readString()
		props := r.readString()
		b.mu.RLock()
		slotFn := b.slots[slotName]
		b.mu.RUnlock()
		if slotFn != nil {
			slotFn(nodeCtx, props)
		}
	}
}

func appendClickEvent(events *[]byte, handlerID uint32) {
	var rec [5]byte
	rec[0] = 1 // EventClick
	binary.LittleEndian.PutUint32(rec[1:5], handlerID)
	*events = append(*events, rec[:]...)
}

type cmdReader struct {
	buf []byte
	pos int
}

func (r *cmdReader) hasMore() bool  { return r.pos < len(r.buf) }
func (r *cmdReader) peekByte() byte { return r.buf[r.pos] }
func (r *cmdReader) readByte() byte { b := r.buf[r.pos]; r.pos++; return b }
func (r *cmdReader) readU32() uint32 {
	v := binary.LittleEndian.Uint32(r.buf[r.pos : r.pos+4])
	r.pos += 4
	return v
}
func (r *cmdReader) readF32() float32 {
	return math.Float32frombits(r.readU32())
}
func (r *cmdReader) readString() string {
	n := int(int32(r.readU32()))
	if n <= 0 {
		return ""
	}
	s := string(r.buf[r.pos : r.pos+n])
	r.pos += n
	return s
}
