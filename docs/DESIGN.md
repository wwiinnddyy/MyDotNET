# MyDotNET 架构设计与决策追踪文档

> 本文档是 `MyDotNET` 项目的单一事实来源（Single Source of Truth），持续记录**讨论的问题**、**已敲定的架构决策**、**Phase 1 落地规格**以及**尚未讨论的后续议题（Backlog）**。

---

## 1. 已确认的核心基线（Locked Decisions）

| 维度 | 决策结果 | 说明 |
| --- | --- | --- |
| **项目定位** | **MyGo 的官方风格扩展库** | 独立仓库 `github.com/wwiinnddyy/MyDotNET`，对外暴露极简根包 `package mydotnet`，深度融入 MyGo 应用，不另起平行框架 |
| **仓库与落盘** | `c:\git\mygo!!!!!\mydotnet` | 独立仓库，与 `mygo` 同级，文档落在 `docs/DESIGN.md` |
| **前端渲染** | **强制 MyGo Native GPU UI**（`mygo/ui`） | 不走 Electron / WebView 路线 |
| **语言分工** | **方案 C：对等双语** | Go 既可写 UI 也可写后端；C# 既可写 UI 也可写后端 |
| **.NET 基线** | **.NET 11 起步** | 减少历史包袱，充分利用最新 C# 语法、Source Generator 与 Native AOT |
| **.NET 运行时** | **Native AOT + JIT（CoreCLR）双支持** | 上层业务与 UI 代码对底层运行时完全无感知 |
| **C# UI 范式** | **纯现代 C# 对象式代码** | 不叠加任何标记语言（无 XAML / Razor），概念与 `mygo/ui` 1:1 对齐 |

---

## 2. 第一阶段架构决策总览（B1 – B7 全部敲定）

| 分支 | 议题 | 状态 | 最终决策 |
| --- | --- | --- | --- |
| **B1** | 仓库形态与文档落盘 | ✅ 已敲定 | 独立仓库 `c:\git\mygo!!!!!\mydotnet`，与 `mygo` 同级，设计文档落在 `docs/DESIGN.md` |
| **B2** | 主入口与进程控制权 | ✅ 已敲定 | 底层固定为 **Go 主进程**（保留无 cgo 优势与原生 GUI 主线程事件循环）；支持 **混合模式**（手写 `main.go`）与 **纯 C# 模式**（工具链生成极薄 Go 壳，启动后把窗口与生命周期控制权移交 C# 入口） |
| **B3.1** | AOT / JIT 切换与 `hostfxr` 分发 | ✅ 已敲定 | 开发期默认 **JIT**（秒级编译 + Rider/VS 断点调试）；发布期通过配置/参数在 `aot` 与 `jit` 间切换；JIT 优先加载随包 Self-Contained Runtime，找不到再回退系统已安装的 .NET 11 Runtime |
| **B3.2** | 线程模型与双 GC 内存所有权 | ✅ 已敲定 | UI 构建与事件分发统一收敛到主线程（后台 `Task`/goroutine 改状态自动派发回 UI 线程并触发重绘）；跨 ABI 绝不互持对方 GC 指针，采用「复用非托管缓冲区 + 同步期内只读借用 / 异步边界显式拷贝释放」 |
| **B4** | C# 现代对象式 UI 模型 | ✅ 已敲定 | `ViewComponent` 类组件 + `[State]` Roslyn Source Generator 自动标脏（AOT 友好）+ 标准 `Microsoft.Extensions.DependencyInjection` 主构造函数注入 + `ViewContext`（提供 Theme / Shortcut / `GoSlot`） |
| **B5** | 双向服务 RPC 契约 | ✅ 已敲定 | 代码优先双向生成（C# Roslyn Source Generator + Go AST，无需手写 IDL）+ 紧凑二进制编解码（AOT 零反射），原生支持 `Task<T>` 异步与 `Channel` / `IAsyncEnumerable<T>` 流式推送 |
| **B6** | Phase 1（MVP）边界与验收 | ✅ 已敲定 | **垂直切片全链路 MVP**：Go 宿主双运行时（.NET 11 JIT + AOT）+ 对称双向 Thin C-ABI + 最小 Command Buffer UI（`Column`/`Row`/`Text`/`Button`/`PrimaryButton` + `[State]` + `OnClick` + `GoSlot`），验收标杆为**双语混编 Counter 窗口在 JIT 与 AOT 下均成功运行** |
| **B7** | 开发工具链与 CLI | ✅ 已敲定 | 用 Go 编写统一的 `mydotnet` CLI（单二进制，与 `mygo` 风格一致）；Phase 1 先建极简 `cmd/mydotnet` 跑通 `jit` / `aot` 切换运行，Phase 2 再补齐热重载、全量绑定生成与跨平台打包 |

---

## 3. Phase 1（MVP）落地架构与目录规划

### 3.1 核心技术骨架

1. **对称双向 Thin C-ABI（统一 AOT 与 JIT）**：
   - `.NET` 导出固定签名函数指针：`mydotnet_init` / `mydotnet_invoke` / `mydotnet_render` / `mydotnet_dispatch_events` / `mydotnet_free`。
   - `Go` 通过 `purego`（无 cgo）加载：AOT 模式直接加载动态库符号；JIT 模式加载 `hostfxr` 拉起 CoreCLR 后通过 `load_assembly_and_get_function_pointer` 获取相同签名的函数指针。
   - 初始化时 Go 将 `GoHostDispatch` 与 `GoInvalidateUI` 回调指针传入 .NET，建立对称双向通信。
2. **Command Buffer UI 引擎**：
   - C# `ViewComponent` 仅在 `[State]` 标脏时执行 `Build(ViewContext)`，将对象树编码进复用的线性非托管字节缓冲（`Span<byte>`），每帧最多 1 次 FFI 提交给 Go。
   - Go 侧极速回放器（Interpreter）将指令流映射为原生 `mygo/ui` 调用，收集当帧触发的交互事件并批量回传给 C# 委托；遇到 `OP_GO_SLOT` 时直接执行注册的 Go `ui.View` 函数。

### 3.2 规划的仓库目录结构

```text
c:\git\mygo!!!!!\mydotnet\
├── docs\
│   └── DESIGN.md                 # 本文档：架构决策与议题追踪
├── cmd\
│   └── mydotnet\                 # 极简 Go CLI（Phase 1 支持 run/build --mode jit|aot）
├── host\                         # Go 侧核心宿主库（无 cgo）
│   ├── abi\                      # Thin C-ABI 定义、非托管缓冲与双向 Dispatch
│   ├── loader\                   # Native AOT 加载器 & hostfxr JIT 加载器
│   ├── rpc\                      # 紧凑二进制 RPC 协议（Go 侧）
│   └── uibridge\                 # Command Buffer 解码器、事件收集器与 GoSlot 挂载
├── dotnet\                       # .NET 11 解决方案（MyDotNET.sln）
│   ├── src\
│   │   ├── MyDotNET.Core\        # Thin C-ABI 入口、内存池、双向 RPC 与线程调度器
│   │   ├── MyDotNET.UI\          # ViewComponent、Column/Row/Text/Button、CommandBuffer 编码器
│   │   └── MyDotNET.Generators\  # Roslyn Source Generator（[State]、[MyGoService]）
│   └── ...
└── examples\
    └── counter-hybrid\           # Phase 1 验收标杆：双语混编 Counter（C# UI + GoSlot + 双向服务调用）
```

---

## 4. 未讨论议题清单（Phase 2+ Backlog）

以下议题已明确归档，暂不阻塞 Phase 1 垂直切片落地，将在 MVP 跑通后逐项展开讨论：

1. **高频交互深度设计（Phase 2）**：
   - 文本输入框 & 系统 IME 本地托管协议（版本号 `revision` 冲突解决）
   - 声明式 GPU 动画下发规范（缓动曲线、弹簧物理、关键帧）
   - 虚拟化大列表（`VirtualList`）可见区间按需构建协议
2. **Go AST 全量 UI 绑定生成器（Phase 2）**：
   - 扫描 `mygo/ui` 自动生成 C# 全量组件 SDK 与 Go 指令解码器的规则、版本同步策略
3. **跨平台适配与打包分发（Phase 2/3）**：
   - macOS（`.app` / `.dmg` / 代码签名与公证）、Linux（`.deb` / `.rpm` / AppImage）、Windows（MSIX / NSIS）下的 AOT 动态库与 Self-Contained Runtime 打包布局
   - 移动端（iOS / Android）可行性评估（iOS 禁止 JIT，需强制 AOT）
4. **极致开发体验 DX（Phase 2）**：
   - C# 热重载（`dotnet watch` / MetadataUpdate）与 Go UI 开发的联合调试流程
   - Rider / VS 一键附加调试配置自动生成
   - 纯 C# 零 Go 样板项目的模板脚手架（`mydotnet init --template csharp` vs `--template hybrid`）
5. **异常处理与崩溃边界（Phase 2）**：
   - .NET 未捕获异常如何安全跨 ABI 边界报告给 Go（避免整个原生进程无声崩溃）
   - 跨语言调用链路追踪与性能分析（帧耗时、FFI 往返耗时、Command Buffer 大小监控）

---

## 5. 变更记录

- **2026-12-11**：完成 `/grill-me` 第一阶段全部顶层设计分支（**B1 – B7**），正式落盘至 `c:\git\mygo!!!!!\mydotnet\docs\DESIGN.md`，明确 Phase 1 垂直切片 MVP 范围与 Phase 2+ 未讨论议题清单。
- **2026-12-11**：完成 Phase 1（MVP）垂直切片全链路落地并通过双模式端到端验证：
  - **JIT 模式**（`hostfxr` + `.NET 11.0.1` CoreCLR）：`TestHybridEndToEnd` 通过（0.11s）。
  - **Native AOT 模式**（`.NET 11.0.1` 原生共享库 `CounterApp.dll`，仅 **1.03 MB**）：`TestHybridEndToEnd` 通过（0.02s）。
- **2026-12-11**：完成 **Phase 2A** 落地并通过双模式端到端验证：
  - 库形态重构：规范 module 为 `github.com/wwiinnddyy/MyDotNET`，对外暴露简洁根包 `mydotnet.go`（`Load`/`Handle`/`Invoke`/`Slot`/`View`/`Mount`），内部细节迁至 `internal/`。
  - Go AST 绑定生成器 `cmd/uigen`：扫描 `mygo/ui` 自动生成 **50 个原生组件**、**223 个样式/布局修饰符**、**15 个强类型枚举**（`UiGenerated.g.cs` + `replay_gen.go`）。
  - Go 侧本地表单状态表 + 受控回调：打通 `TextInput`（IME 本地托管 `OnChange(string)`）、`Checkbox`（`OnChange(bool)`）、`Divider`、`Badge` 与 `UiTheme`。
  - **JIT**（0.13s）与 **Native AOT**（0.04s）端到端测试均 0 警告 0 错误通过。
- **2026-12-11**：完成 **Phase 2B** 落地（零修改 `../mygo` 的 MyGo 构建流深度集成）：
  - 新增 `mydotnet.json` 清单与 `mydotnet.LoadManifest`（`//go:embed` 零硬编码路径 + 开发期时间戳增量 `AutoBuild` + 环境变量 `MYDOTNET_MODE`/`MYDOTNET_AUTOBUILD` 覆盖）。
  - 新增 `mydotnet.StageManifest` 与 `cmd/mydotnet stage`，将 `.NET 11` 产物增量同步至 MyGo 原生资源目录 `resources/<goos>-<goarch>/mydotnet/<name>/`，实现与 `mygo build` 零配置打包集成。
  - `examples/counter-hybrid` 全量迁移至 `mydotnet.json`，JIT（0.20s）、Native AOT（0.02s）与 `StageManifest`（0.02s）端到端测试全绿。
- **2026-12-11**：同步跟进远程主线 `github.com/egoist/mygo@v1.0.0-beta.11.0.20261211072930-c4e4f37e9c2d`（移除本地 `replace`）：
  - 全面适配新版 `mygo/ui` + `mygo/style` 细粒度响应式保留树架构（`ui.View(func())`、`ui.Dynamic`、`ui.NewSignal`、`ui.Effect`、`style.Attr`）。
  - 升级 `cmd/uigen` 自动通过 `go list` 解析 `go.mod` 依赖路径，双包扫描生成 **43 个原生组件** 与 **148 个样式/布局修饰符**，双模式端到端测试全部通过。
