# MyDotNET

> [English](README.md) | **简体中文**

**面向 Go 与 .NET 11 的对等双语桌面开发工具链与运行时框架：基于 MyGo Native GPU UI，在无 Electron、无 WebView、无 cgo 的前提下，同时支持 .NET 11 JIT（CoreCLR）与 Native AOT。**

> **当前状态：Phase 1 早期预览版** — 垂直切片 MVP 已在 Windows（`win-x64`）上完成端到端实现与验证，同时跑通 `.NET 11 JIT` 与 `.NET 11 Native AOT`（原生共享库仅 **1.03 MB**）。完整架构决策记录请查阅 [docs/DESIGN.md](docs/DESIGN.md)。

---

## 架构概览

传统的 `.NET + Electron` 桌面架构长期受限于 Chromium 的高内存占用、松散的本地 HTTP/IPC 边界以及重复手写的胶水代码。**MyDotNET** 用 **MyGo 的纯 Go 原生 GPU UI（`mygo/ui`）** 彻底替换渲染与宿主层，并通过对称、无 cgo 的 Thin C-ABI 将 **.NET 11** 直接托管在同一进程内。

MyDotNET 采用**对等双语模型（方案 C）**：
- **Go** 既可编写原生 GPU UI，也可编写后端服务。
- **C#（.NET 11）** 既可编写现代对象式 UI（100% 纯 C#，不叠加任何标记语言），也可编写后端服务。
- 双方可在进程内直接嵌套彼此的 UI 组件，并同步/异步互调对方的后端服务。

```mermaid
flowchart LR
    subgraph GoHost["Go 主进程 (Pure Go, 无 cgo)"]
        Main["OS 主线程 / mygo.App.Run()"]
        UI["mygo/ui 原生 GPU 渲染器"]
        Bridge["host/uibridge (指令流回放器 & 事件收集器)"]
        ABI["host/abi (对称 Thin C-ABI)"]
        Loader["host/loader (purego)"]
        GoSvc["Go 后端服务 & GoSlot 原生组件"]

        Main --> UI
        UI <--> Bridge
        Bridge <--> ABI
        Bridge <--> GoSvc
        ABI <--> GoSvc
        ABI --> Loader
    end

    subgraph DotNet["进程内 .NET 11 模块 (同一份业务代码)"]
        direction TB
        JIT["JIT 模式: hostfxr + CoreCLR (优先随包 / 回退系统)"]
        AOT["Native AOT 模式: 原生共享库 (~1 MB)"]
        Entry["统一 [UnmanagedCallersOnly] 5 符号 C-ABI"]
        Core["MyDotNET.Core (NativeBuffer & 双向路由)"]
        UIMod["MyDotNET.UI (ViewComponent, [State] 生成器, CommandBuffer)"]
        DotSvc["C# 后端服务 & 标准 DI"]

        JIT --> Entry
        AOT --> Entry
        Entry <--> Core
        Core <--> UIMod
        Core <--> DotSvc
    end

    Loader <-->|"Thin C-ABI (5 个统一函数指针)"| Entry
```

---

## 核心底层原理

### 1. 无 cgo 统一双运行时宿主（`purego` + `hostfxr` / Native AOT）
MyGo 的核心工程优势之一是 **Pure Go（无 cgo）**，MyDotNET 完整保留了这一约束：
- **JIT** 与 **Native AOT** 共享同一组 `[UnmanagedCallersOnly(CallConvs = [typeof(CallConvCdecl)])]` 入口点（`mydotnet_init`、`mydotnet_invoke`、`mydotnet_render`、`mydotnet_dispatch_events`、`mydotnet_free`）。
- **Native AOT 模式**：Go 直接加载编译出的原生共享库，通过 `purego` 绑定上述 5 个导出符号。
- **JIT 模式**：Go 通过 `purego` 加载 `hostfxr`（优先查找随包 Self-Contained Runtime，找不到再回退系统已安装的 `.NET 11`），拉起 CoreCLR 后通过 `load_assembly_and_get_function_pointer` + `UNMANAGEDCALLERSONLY_METHOD` 获取**签名完全一致**的 5 个函数指针。
- 两种模式最终收束为同一结构体 `loader.Symbols`，上层 `host/abi`、`host/uibridge` 与业务代码对底层运行时**完全无感知**——开发期默认跑 JIT（秒级编译 + Rider/VS 完整断点调试），发布期可按需一键切换为 **Native AOT** 或 **JIT**。

### 2. 对称双向 Thin C-ABI
在 `mydotnet_init` 阶段，Go 将 `GoHostDispatch` 与 `GoInvalidateUI` 两个 `purego.NewCallback` 回调指针传入 `.NET`。配合 `.NET` 侧的 `mydotnet_invoke`，双方在同一进程内建立对称的二进制 RPC 通道，彻底告别本地端口冲突、HTTP 序列化与多进程保活问题。

### 3. Command Buffer GPU 渲染管线
`mygo/ui` 是即时模式 GPU 渲染框架。如果 C# 每调用一个组件或样式修饰符都跨一次 FFI 边界，在 60–120 FPS 下会引发严重的 FFI 与 UTF-16/UTF-8 编码开销。

MyDotNET 通过**脏标记驱动的扁平二进制 Command Buffer** 解决该瓶颈：
1. C# 组件继承 `ViewComponent`，配合零反射的 Roslyn 增量源生成器（`MyDotNET.Generators`）解析 `[State]` 字段。
2. `Build(ViewContext)` **仅在组件标脏时执行**；画面静止时零跨语言 UI 重算，Go 侧直接复播缓存指令流。
3. 组件标脏时，C# 将对象树编码进复用的非托管字节缓冲，**整帧仅过 1 次 FFI** 提交给 Go。
4. Go 侧 `host/uibridge` 顺序解码并直接调用原生 `mygo/ui` API，收集当帧触发的交互事件并批量回传给 C# 委托。

### 4. 双 GC 内存所有权与主线程收敛
Go GC 与 .NET GC 同进程共存时，必须严格划清内存与线程边界：
- **绝不互持对方 GC 指针**：跨 ABI 传递二进制数据时，不长期暴露任何受托管/GC 移动的堆指针。
- **复用非托管传输缓冲**：`.NET` 侧使用 `NativeMemory` 管理的 `NativeBuffer` 写入指令流与 RPC 负载，Go 在同步 FFI 周期内只读借用并即时拷贝。
- **UI 主线程收敛**：所有 UI 构建、指令回放与事件分发统一收敛在 OS 主线程；后台 `.NET` `Task` 或 Go goroutine 修改状态时，通过 `GoInvalidateUI` 安全唤醒主线程重绘。

---

## 现代对象式 C# UI（零标记语言）

MyDotNET 不叠加 XAML、Razor 或任何额外标记语言。C# UI 完全使用**强类型纯 C#（.NET 11）对象式代码**编写，概念与 `mygo/ui` 1:1 对齐，并可通过 `GoSlot` 直接在 C# 视图树中嵌入原生 Go 组件：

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

            // 在 C# UI 中直接调用 Go 后端服务
            new Button("Ping Go", key: "ping-go")
                .OnClick(PingGoBackend),

            new Text(GoReply).FontSize(12),

            // 在 C# 视图树中直接嵌入原生 Go mygo/ui 组件
            new GoSlot("go-badge", $"count={Count}"),
        }
        .Fill()
        .Center()
        .Gap(14);
}
```

---

## 快速开始

### 环境要求
- **Go**：`1.27.3+`
- **.NET SDK**：`.NET 11`（`11.0.100+`）
- **MyGo**：通过 Go Modules 自动拉取远程最新主线版本（`github.com/egoist/mygo` 细粒度响应式 UI + `mygo/style`）
- **平台支持现状**：
  - **Windows（`win-x64`）**：Phase 1 已完整跑通（支持 `hostfxr.dll` JIT 模式与 Native AOT 共享 DLL）。
  - **macOS / Linux**：规划于 Phase 2 补齐 `dlopen` / `libhostfxr.{dylib,so}` 加载器。

### 构建并运行示例应用

```powershell
# 运行 Native UI 组件展示厅 Gallery（通过 mydotnet.json 自动增量构建 .NET 11）
go run ./examples/gallery            # JIT 模式（默认 devMode）
go run ./examples/gallery -mode aot  # Native AOT 模式（约 1 MB 原生 DLL）

# 运行双语混编 Counter 示例
go run ./examples/counter-hybrid
go run ./examples/counter-hybrid -mode aot
```

### 运行双模式端到端集成测试

```powershell
# 1. 构建 JIT 产物并发布 Native AOT 共享库
go run ./cmd/mydotnet build --mode jit
go run ./cmd/mydotnet build --mode aot

# 2. 验证 JIT 全链路（hostfxr + 双向 RPC + Command Buffer + GoSlot）
$env:MYDOTNET_TEST_MODE="jit"; go test -v -count=1 ./examples/counter-hybrid/...

# 3. 验证 Native AOT 全链路（原生 DLL + 双向 RPC + Command Buffer + GoSlot）
$env:MYDOTNET_TEST_MODE="aot"; go test -v -count=1 ./examples/counter-hybrid/...
```

---

## Roadmap

完整的设计决策与未讨论议题清单维护在 [docs/DESIGN.md](docs/DESIGN.md)。

### Phase 1 — 垂直切片 MVP（已完成）
- [x] 无 cgo Go 宿主加载器，统一支持 `.NET 11 JIT`（`hostfxr`）与 `Native AOT`
- [x] 对称双向 Thin C-ABI 与非托管 `NativeBuffer` 内存边界
- [x] 现代对象式 C# UI（`ViewComponent`、`Column`、`Row`、`Text`、`Button`、`PrimaryButton`、`GoSlot`）
- [x] Roslyn 增量源生成器实现 `[State]` 自动标脏（AOT 兼容）
- [x] Command Buffer 编解码与事件批量回传，原生回放至 `mygo/ui`
- [x] 极简 `cmd/mydotnet` CLI（支持 `build` / `run` 一键切换 `--mode jit|aot`）
- [x] 双语混编 Counter 示例与双模式端到端测试（`examples/counter-hybrid`）

### Phase 2A — 标准 MyGo 库形态与全自动 UI 绑定生成器（已完成）
- [x] 标准 Go 库形态收拢（`github.com/wwiinnddyy/MyDotNET` 简洁根包 API + `internal/` 封装）
- [x] **Go AST UI 绑定生成器（`cmd/uigen`）**：自动扫描 `mygo/ui` 生成 **50 个原生组件**、**223 个样式/布局修饰符** 与 **15 个强类型枚举**（同步产出 `UiGenerated.g.cs` 与 `replay_gen.go`）
- [x] **Go 本地托管表单控件与主题**：`TextInput`（0 延迟 Go 本地 IME 托管 + `OnChange(string)`）、`Checkbox`（`OnChange(bool)`）、`Divider`、`Badge` 与 `UiTheme`
- [x] `.NET 11 JIT`（0.13s）与 `.NET 11 Native AOT`（0.04s）双模式端到端验证通过

### Phase 2B — MyGo 构建与打包流深度集成（已完成）
- [x] 声明式 `mydotnet.json` + `//go:embed` + `mydotnet.LoadManifest`（零硬编码产物路径，保持 `mygo` 上游零修改）
- [x] 开发期时间戳增量 **AutoBuild**（改动 `.cs`/`.csproj` 后自动触发 `dotnet build` / `dotnet publish`）
- [x] `mydotnet.StageManifest` 与 `cmd/mydotnet stage`：将 `.NET 11` 产物增量同步到 `resources/<goos>-<goarch>/mydotnet/<name>/`，与 `mygo build` 零配置自动打包对齐

### Phase 2C+ — 后续规划
- [ ] **异步与流式 RPC**：Roslyn Source Generator + Go AST 双向生成 `Task<T>` 与 `IAsyncEnumerable<T>` / Go Channel 绑定
- [ ] **高级 GPU 交互原语**：声明式 120fps GPU 动画与虚拟化大列表
- [ ] **跨平台与极致 DX**：macOS / Linux 加载器（`dlopen` / `libhostfxr`）、C# 热重载与 Rider/VS 联合调试

---

## 开源协议

[MIT](LICENSE) © 2026 wwiinnddyy
