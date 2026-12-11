// Package mydotnet integrates .NET 11 (both JIT via hostfxr and Native AOT)
// into MyGo desktop applications as a standard pure-Go library (no cgo).
//
// Usage inside any MyGo app:
//
//	rt, err := mydotnet.Load(mydotnet.Options{
//		Mode:              mydotnet.ModeJIT,
//		RuntimeConfigPath: "MyApp.runtimeconfig.json",
//		AssemblyPath:      "MyApp.dll",
//		EntryTypeName:     "MyApp.NativeEntry, MyApp",
//	})
//	rt.Handle(1001, myGoService)
//	rt.Slot("go-badge", func(c *ui.Context, props string) { ... })
//	mygo.NewWindow(mygo.WindowOptions{Content: rt.View(1)})
package mydotnet

import (
	"github.com/egoist/mygo/ui"
	"github.com/wwiinnddyy/MyDotNET/internal/abi"
	"github.com/wwiinnddyy/MyDotNET/internal/loader"
	"github.com/wwiinnddyy/MyDotNET/internal/uibridge"
)

// Mode selects how the .NET 11 module is loaded into the MyGo process.
type Mode = loader.Mode

const (
	ModeAOT = loader.ModeAOT
	ModeJIT = loader.ModeJIT
)

// Options configures loading a .NET 11 module (JIT or Native AOT).
type Options = loader.Config

// ServiceHandler handles a synchronous binary RPC call originating from .NET.
type ServiceHandler = abi.ServiceHandler

// SlotRenderer renders a native Go mygo/ui component embedded inside a C# GoSlot.
type SlotRenderer = uibridge.SlotRenderer

// Runtime is a loaded in-process .NET 11 module bound to MyGo's Native GPU UI.
type Runtime struct {
	host   *abi.Host
	bridge *uibridge.Bridge
}

// Load loads a .NET 11 module (JIT via hostfxr or Native AOT shared library)
// and initializes the symmetric bidirectional Thin C-ABI.
func Load(opts Options) (*Runtime, error) {
	host, err := abi.NewHost(opts)
	if err != nil {
		return nil, err
	}
	return &Runtime{
		host:   host,
		bridge: uibridge.NewBridge(host),
	}, nil
}

// Handle registers a Go service method callable from .NET.
func (r *Runtime) Handle(methodID uint32, handler ServiceHandler) {
	r.host.RegisterService(methodID, handler)
}

// Invoke synchronously calls a .NET service method with a binary payload.
func (r *Runtime) Invoke(methodID uint32, req []byte) ([]byte, error) {
	return r.host.Invoke(methodID, req)
}

// Slot registers a native Go mygo/ui component that C# views can embed via `new GoSlot(name, props)`.
func (r *Runtime) Slot(name string, fn SlotRenderer) {
	r.bridge.RegisterGoSlot(name, fn)
}

// View returns a *ui.Content backed by the C# ViewComponent with the given viewID,
// ready to pass directly to mygo.WindowOptions.Content.
func (r *Runtime) View(viewID uint32) *ui.Content {
	return r.bridge.View(viewID)
}

// Mount renders a C# ViewComponent inline inside any native Go mygo/ui view function.
func (r *Runtime) Mount(c *ui.Context, viewID uint32) {
	r.bridge.RenderView(c, viewID)
}

// RenderRaw exposes the raw Command Buffer render step (useful for testing/diagnostics).
func (r *Runtime) RenderRaw(viewID uint32, forceRebuild bool) ([]byte, bool, error) {
	return r.host.Render(viewID, forceRebuild)
}

// DispatchEventsRaw sends raw batched UI events to .NET (useful for testing/diagnostics).
func (r *Runtime) DispatchEventsRaw(viewID uint32, events []byte) error {
	return r.host.DispatchEvents(viewID, events)
}

// EncodeString encodes a UTF-8 string using MyDotNET's length-prefixed binary format.
func EncodeString(s string) []byte { return abi.EncodeString(s) }

// DecodeString decodes a UTF-8 string from MyDotNET's length-prefixed binary format.
func DecodeString(b []byte) string { return abi.DecodeString(b) }
