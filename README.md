# MyDotNET

> **English** | [简体中文](README.zh-CN.md)

**A peer-to-peer Go + .NET 11 desktop toolchain and runtime coupling MyGo's Native GPU UI with both .NET 11 JIT (CoreCLR) and Native AOT — without Electron, without WebView, and without cgo.**

> **Status: Phase 1 Early Preview** — The vertical slice MVP is implemented and verified end-to-end on Windows (`win-x64`) under both `.NET 11 JIT` and `.NET 11 Native AOT` (`1.03 MB` native shared library). See [docs/DESIGN.md](docs/DESIGN.md) for the full architecture decision log.

---

## Architecture Overview

Traditional `.NET + Electron` desktop stacks suffer from heavy Chromium memory footprints, loose HTTP/IPC boundaries, and duplicated glue code. **MyDotNET** replaces the entire presentation and host layer with **MyGo's pure-Go Native GPU UI (`mygo/ui`)** while hosting **.NET 11** in-process through a symmetric, zero-cgo C-ABI boundary.

MyDotNET adopts a **peer-to-peer bilingual model**:
- **Go** can author both native GPU UI and backend services.
- **C# (.NET 11)** can author both modern object-oriented UI (pure C#, zero markup languages) and backend services.
- Both languages can embed each other's UI components and invoke each other's services synchronously in-process.

```mermaid
flowchart LR
    subgraph GoHost["Go Host Process (Pure Go, No cgo)"]
        Main["OS Main Thread / mygo.App.Run()"]
        UI["mygo/ui Native GPU Renderer"]
        Bridge["host/uibridge (Command Replayer & Event Collector)"]
        ABI["host/abi (Symmetric Thin C-ABI)"]
        Loader["host/loader (purego)"]
        GoSvc["Go Backend Services & GoSlot Views"]

        Main --> UI
        UI <--> Bridge
        Bridge <--> ABI
        Bridge <--> GoSvc
        ABI <--> GoSvc
        ABI --> Loader
    end

    subgraph DotNet["In-Process .NET 11 Module (Same Codebase)"]
        direction TB
        JIT["JIT Mode: hostfxr + CoreCLR (Self-Contained / System)"]
        AOT["Native AOT Mode: Native Shared Library (~1 MB)"]
        Entry["Unified [UnmanagedCallersOnly] 5-Symbol C-ABI"]
        Core["MyDotNET.Core (NativeBuffer & Bidirectional Dispatch)"]
        UIMod["MyDotNET.UI (ViewComponent, [State] Gen, CommandBuffer)"]
        DotSvc["C# Backend Services & DI"]

        JIT --> Entry
        AOT --> Entry
        Entry <--> Core
        Core <--> UIMod
        Core <--> DotSvc
    end

    Loader <-->|"Thin C-ABI (5 Function Pointers)"| Entry
```

---

## Core Design Principles

### 1. Zero-cgo Unified Runtime Hosting (`purego` + `hostfxr` / Native AOT)
MyGo's build model relies on **pure Go without cgo**. MyDotNET preserves this invariant completely:
- Both **JIT** and **Native AOT** targets compile the exact same `[UnmanagedCallersOnly(CallConvs = [typeof(CallConvCdecl)])]` entrypoints (`mydotnet_init`, `mydotnet_invoke`, `mydotnet_render`, `mydotnet_dispatch_events`, `mydotnet_free`).
- In **Native AOT mode**, Go loads the compiled native shared library directly and binds the 5 exported symbols via `purego`.
- In **JIT mode**, Go loads `hostfxr` (preferring a self-contained runtime alongside the assembly, falling back to system-installed `.NET 11`), initializes CoreCLR, and resolves the exact same 5 methods via `load_assembly_and_get_function_pointer` with `UNMANAGEDCALLERSONLY_METHOD`.
- Because both loaders return identical `loader.Symbols`, upper layers (`host/abi`, `host/uibridge`, and user code) are **100% runtime-agnostic**. Developers enjoy fast JIT iteration and full Rider/VS debugging during `dev`, and can ship either **Native AOT** or **JIT** builds without rewriting code.

### 2. Symmetric Bidirectional Thin C-ABI
During `mydotnet_init`, Go passes two `purego.NewCallback` function pointers (`GoHostDispatch` and `GoInvalidateUI`) into `.NET`. Combined with `.NET`'s `mydotnet_invoke`, both sides communicate over a symmetric binary RPC channel without local TCP ports, HTTP serialization, or child-process management.

### 3. Command Buffer GPU Rendering Pipeline
`mygo/ui` is an immediate-mode GPU UI toolkit. Crossing the FFI boundary per widget or modifier call at 60–120 FPS would bottleneck on FFI overhead and UTF-16/UTF-8 conversions.

MyDotNET solves this with a **dirty-driven flat binary Command Buffer**:
1. C# components inherit from `ViewComponent` and declare reactive fields with `[State]`, powered by a zero-reflection Roslyn Incremental Source Generator (`MyDotNET.Generators`).
2. `Build(ViewContext)` executes **only when a component is marked dirty**. Static frames incur **zero cross-language UI recomputation** — Go simply replays its cached command buffer.
3. On dirty frames, the C# object tree is encoded into a compact opcode stream inside a reusable unmanaged buffer and handed to Go in **a single FFI call**.
4. Go's `host/uibridge` replays the stream directly onto native `mygo/ui` primitives, batches triggered interaction events (`OnClick`, etc.), and dispatches them back to C# delegates in one round-trip.

### 4. Dual-GC Memory Ownership & Main-Thread Convergence
When the Go GC and the .NET GC coexist inside one process, cross-runtime pointer lifetime must be strictly governed:
- **No cross-GC pointer retention**: Neither runtime ever holds a long-lived pointer into the other runtime's managed/GC heap.
- **Unmanaged transfer buffers**: `.NET` writes command streams and RPC payloads into reusable `NativeMemory`-backed `NativeBuffer`s; Go copies out synchronously during the FFI call before returning.
- **Main-thread UI convergence**: All UI builds, command replays, and event dispatches run on the OS main thread. Background `.NET` `Task`s or Go goroutines signal `GoInvalidateUI` to schedule a safe redraw.

---

## Modern Object-Oriented C# UI (Zero Markup)

MyDotNET intentionally avoids XAML, Razor, or any secondary markup language. C# UI is authored in **100% pure, strongly-typed C# (.NET 11)** with concepts mapped 1:1 to `mygo/ui` — and can embed native Go UI components directly via `GoSlot`:

```csharp
public partial class CounterView : ViewComponent
{
    [State] private int _count;
    [State] private string _goReply = "Click 'Ping Go' to call Go backend";

    public override ViewNode Build(ViewContext ctx) =>
        new Column
        {
            new Text($"{Count}").FontSize(56).Bold(),
            new Row
            {
                new Button("−", key: "decrement")
                    .Label("Decrement").Width(48)
                    .OnClick(() => Count--),

                new Button("Reset", key: "reset")
                    .Disabled(Count == 0)
                    .OnClick(() => Count = 0),

                new PrimaryButton("+", key: "increment")
                    .Label("Increment").Width(48)
                    .OnClick(() => Count++),
            }
            .Gap(8),

            // Invoke a Go backend service directly from C# UI
            new Button("Ping Go", key: "ping-go")
                .OnClick(PingGoBackend),

            new Text(GoReply).FontSize(12),

            // Embed a native Go mygo/ui component inside this C# view
            new GoSlot("go-badge", $"count={Count}"),
        }
        .Fill()
        .Center()
        .Gap(14);
}
```

---

## Quick Start

### Prerequisites
- **Go**: `1.27.3+`
- **.NET SDK**: `.NET 11` (`11.0.100+`)
- **MyGo**: Resolved automatically via Go modules (`github.com/egoist/mygo` latest mainline reactive UI + `mygo/style`)
- **Platform Support**:
  - **Windows (`win-x64`)**: Fully supported in Phase 1 (both JIT via `hostfxr.dll` and Native AOT shared DLL).
  - **macOS / Linux**: Planned in Phase 2 (adding `dlopen` / `libhostfxr.{dylib,so}` loader counterparts).

### Build & Run the Examples

```powershell
# Run the Native UI Component Gallery (auto-builds .NET 11 via mydotnet.json)
go run ./examples/gallery            # JIT mode (default devMode)
go run ./examples/gallery -mode aot  # Native AOT mode (~1 MB native DLL)

# Run the Hybrid Counter example
go run ./examples/counter-hybrid
go run ./examples/counter-hybrid -mode aot
```

### Run End-to-End Integration Tests (Both Runtimes)

```powershell
# 1. Build JIT & publish Native AOT artifacts
go run ./cmd/mydotnet build --mode jit
go run ./cmd/mydotnet build --mode aot

# 2. Verify JIT end-to-end (hostfxr + bidirectional RPC + Command Buffer + GoSlot)
$env:MYDOTNET_TEST_MODE="jit"; go test -v -count=1 ./examples/counter-hybrid/...

# 3. Verify Native AOT end-to-end (native DLL + bidirectional RPC + Command Buffer + GoSlot)
$env:MYDOTNET_TEST_MODE="aot"; go test -v -count=1 ./examples/counter-hybrid/...
```

---

## Roadmap

Full design decisions and backlog are maintained in [docs/DESIGN.md](docs/DESIGN.md).

### Phase 1 — Vertical Slice MVP (Completed)
- [x] Zero-cgo Go host loader supporting both `.NET 11 JIT` (`hostfxr`) and `Native AOT`
- [x] Symmetric bidirectional Thin C-ABI & unmanaged `NativeBuffer` memory boundary
- [x] Object-oriented C# UI (`ViewComponent`, `Column`, `Row`, `Text`, `Button`, `PrimaryButton`, `GoSlot`)
- [x] Roslyn Incremental Source Generator for `[State]` dirty tracking (AOT-compatible)
- [x] Command Buffer encoder/replayer + batched event dispatch onto `mygo/ui`
- [x] Minimal `cmd/mydotnet` CLI (`build` / `run` with `--mode jit|aot`)
- [x] End-to-end verified hybrid example (`examples/counter-hybrid`)

### Phase 2A — Standard MyGo Library & Auto-Generated UI SDK (Completed)
- [x] Standard pure-Go library entrypoint (`github.com/wwiinnddyy/MyDotNET` root package + `internal/` encapsulation)
- [x] **Go AST UI Binding Generator (`cmd/uigen`)**: Scans `mygo/ui` to automatically generate **50 native widgets**, **223 modifiers**, and **15 strongly-typed enums** across C# (`UiGenerated.g.cs`) and Go (`replay_gen.go`)
- [x] **Go-Hosted Form Controls & Theme**: `TextInput` (0-latency Go-hosted IME + `OnChange(string)`), `Checkbox` (`OnChange(bool)`), `Divider`, `Badge`, and `UiTheme`
- [x] End-to-end verified in both `.NET 11 JIT` (0.13s) and `.NET 11 Native AOT` (0.04s)

### Phase 2B — MyGo Build & Packaging Integration (Completed)
- [x] Declarative `mydotnet.json` + `//go:embed` + `mydotnet.LoadManifest` (zero hardcoded output paths)
- [x] Dev-time incremental **AutoBuild** (auto-runs `dotnet build` / `dotnet publish` when `.cs`/`.csproj` sources change)
- [x] `mydotnet.StageManifest` & `cmd/mydotnet stage`: stages `.NET 11` artifacts into `resources/<goos>-<goarch>/mydotnet/<name>/` for zero-config `mygo build` bundling

### Phase 2C+ — Upcoming
- [ ] **Async & Streaming RPC**: Roslyn Source Generator + Go AST codegen for `Task<T>` and `IAsyncEnumerable<T>` / Go channels
- [ ] **Advanced GPU Primitives**: Declarative 120fps GPU animations and virtualized large lists
- [ ] **Cross-Platform & DX**: macOS/Linux loaders (`dlopen` / `libhostfxr`), C# hot reload & Rider/VS attach-debugging

---

## License

[MIT](LICENSE) © 2026 wwiinnddyy
