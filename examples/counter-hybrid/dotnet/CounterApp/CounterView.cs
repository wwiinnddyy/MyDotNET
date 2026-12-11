using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using MyDotNET.Core;
using MyDotNET.UI;

namespace CounterApp;

public static class ServiceIds
{
    public const uint GoPing = 1001;
    public const uint DotNetRuntimeInfo = 2001;
}

public partial class CounterView : ViewComponent
{
    [State] private int _count;
    [State] private string _note = "Hello MyGo + .NET 11";
    [State] private bool _showBadge = true;
    [State] private string _goReply = "Click 'Ping Go' to call Go backend";

    private readonly string _modeLabel = RuntimeFeature.IsDynamicCodeSupported
        ? ".NET 11 JIT"
        : ".NET 11 Native AOT";

    public override ViewNode Build(ViewContext ctx) =>
        new Column
        {
            new Row
            {
                new Text("MyDotNET Hybrid").FontSize(16).Bold(),
                new Badge(_modeLabel),
            }
            .Gap(8),

            new Text($"{Count}").FontSize(48).Bold(),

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

            new Divider(),

            // Go-hosted IME TextInput (auto-generated from mygo/ui)
            new TextInput(Note, key: "note-input")
                .Width(280)
                .OnChange(v => Note = v),

            // Bidirectional Checkbox (auto-generated from mygo/ui)
            new Checkbox(ShowBadge, "Show Go Native Slot", key: "show-badge")
                .OnChange(v => ShowBadge = v),

            new Button("Ping Go", key: "ping-go")
                .OnClick(PingGoBackend),

            new Text(GoReply)
                .FontSize(12)
                .TextColor(ctx.Theme.TextMuted),

            // Embed a native Go mygo/ui component inside this C# UI tree
            ShowBadge
                ? new GoSlot("go-badge", $"count={Count};note={Note}")
                : new Text("Go Native Slot hidden").FontSize(12).TextColor(ctx.Theme.TextMuted),
        }
        .Fill()
        .Center()
        .Gap(12);

    private void PingGoBackend()
    {
        byte[] resp = MyDotNETRuntime.InvokeHost(ServiceIds.GoPing, buf =>
        {
            buf.WriteString($"hello-from-csharp:{Count}:{Note}");
        });
        var reader = new BinaryPayloadReader(resp);
        GoReply = reader.ReadString();
    }
}

/// <summary>
/// Unified Thin C-ABI entrypoints shared identically by Native AOT (DLL exports)
/// and JIT (hostfxr UNMANAGEDCALLERSONLY_METHOD).
/// </summary>
public static unsafe class NativeEntry
{
    private static readonly ViewHost _viewHost = new();

    private static void Bootstrap()
    {
        MyDotNETRuntime.AttachViewHost(_viewHost);
        _viewHost.Mount(1, new CounterView());

        // Expose a .NET backend service callable from Go
        MyDotNETRuntime.RegisterService(ServiceIds.DotNetRuntimeInfo, (_, resp) =>
        {
            string mode = RuntimeFeature.IsDynamicCodeSupported ? "JIT" : "AOT";
            resp.WriteString($"{mode}|{RuntimeInformation.FrameworkDescription}");
        });
    }

    [UnmanagedCallersOnly(EntryPoint = "mydotnet_init", CallConvs = [typeof(CallConvCdecl)])]
    public static int Init(nint hostDispatchPtr, nint hostInvalidatePtr)
        => MyDotNETRuntime.Init(hostDispatchPtr, hostInvalidatePtr, Bootstrap);

    [UnmanagedCallersOnly(EntryPoint = "mydotnet_invoke", CallConvs = [typeof(CallConvCdecl)])]
    public static int Invoke(uint methodId, byte* reqPtr, int reqLen, byte** respPtr, int* respLen)
        => MyDotNETRuntime.InvokeFromHost(methodId, reqPtr, reqLen, respPtr, respLen);

    [UnmanagedCallersOnly(EntryPoint = "mydotnet_render", CallConvs = [typeof(CallConvCdecl)])]
    public static int Render(uint viewId, int forceRebuild, byte** outBufPtr, int* outBufLen)
        => MyDotNETRuntime.RenderFromHost(viewId, forceRebuild, outBufPtr, outBufLen);

    [UnmanagedCallersOnly(EntryPoint = "mydotnet_dispatch_events", CallConvs = [typeof(CallConvCdecl)])]
    public static int DispatchEvents(uint viewId, byte* eventsPtr, int eventsLen)
        => MyDotNETRuntime.DispatchEventsFromHost(viewId, eventsPtr, eventsLen);

    [UnmanagedCallersOnly(EntryPoint = "mydotnet_free", CallConvs = [typeof(CallConvCdecl)])]
    public static void Free(byte* ptr)
        => MyDotNETRuntime.Free(ptr);
}
