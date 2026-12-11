package loader

import "fmt"

// Mode selects how the .NET 11 runtime is loaded into the Go host process.
type Mode string

const (
	ModeAOT Mode = "aot"
	ModeJIT Mode = "jit"
)

// Config describes how to locate and load a .NET 11 module.
type Config struct {
	Mode Mode

	// AOTPath is the compiled Native AOT shared library (.dll/.dylib/.so).
	AOTPath string

	// JIT mode fields (hostfxr):
	RuntimeConfigPath string // e.g. CounterApp.runtimeconfig.json
	AssemblyPath      string // e.g. CounterApp.dll
	EntryTypeName     string // e.g. "CounterApp.NativeEntry, CounterApp"
	HostFxrPath       string // Optional explicit path; empty = auto-discover (self-contained then system .NET 11)
}

// Symbols holds the unified Thin C-ABI function pointers shared identically by AOT and JIT.
type Symbols struct {
	Init           func(hostDispatch, hostInvalidate uintptr) int32
	Invoke         func(methodID uint32, reqPtr uintptr, reqLen int32, respPtrOut, respLenOut uintptr) int32
	Render         func(viewID uint32, forceRebuild int32, outPtr, outLen uintptr) int32
	DispatchEvents func(viewID uint32, eventsPtr uintptr, eventsLen int32) int32
	Free           func(ptr uintptr)
}

// Load loads the .NET 11 module according to cfg.Mode and returns unified C-ABI symbols.
func Load(cfg Config) (*Symbols, error) {
	switch cfg.Mode {
	case ModeAOT:
		if cfg.AOTPath == "" {
			return nil, fmt.Errorf("loader: AOTPath is required for aot mode")
		}
		return loadAOT(cfg.AOTPath)
	case ModeJIT:
		if cfg.RuntimeConfigPath == "" || cfg.AssemblyPath == "" || cfg.EntryTypeName == "" {
			return nil, fmt.Errorf("loader: RuntimeConfigPath, AssemblyPath, and EntryTypeName are required for jit mode")
		}
		return loadJIT(cfg)
	default:
		return nil, fmt.Errorf("loader: unsupported mode %q (expected %q or %q)", cfg.Mode, ModeAOT, ModeJIT)
	}
}
