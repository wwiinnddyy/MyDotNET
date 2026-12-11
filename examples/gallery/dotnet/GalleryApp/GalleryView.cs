using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using MyDotNET.Core;
using MyDotNET.UI;

namespace GalleryApp;

public static class GalleryServices
{
    public const uint GoSystemInfo = 1001;
    public const uint DotNetRuntimeInfo = 2001;
}

public partial class GalleryView : ViewComponent
{
    private static readonly string[] Categories =
    [
        "Overview",
        "Buttons",
        "Inputs",
        "Layout",
        "Hybrid",
    ];

    [State] private int _activeTab;
    [State] private int _clickCount;
    [State] private bool _toggleOn = true;
    [State] private bool _checkboxChecked = true;
    [State] private bool _switchOn = true;
    [State] private string _textValue = "Hello from .NET 11 Native UI";
    [State] private string _searchQuery = "";
    [State] private string _notes = "Multi-line TextArea hosted natively by Go IME.\nTry typing here with zero FFI latency!";
    [State] private float _sliderValue = 65f;
    [State] private float _stepperValue = 5f;
    [State] private int _ratingValue = 4;
    [State] private bool _detailsOpen = true;
    [State] private string _goInfo = "Click 'Fetch Go Runtime Info' to invoke Go backend";

    private readonly string _modeBadge = RuntimeFeature.IsDynamicCodeSupported
        ? ".NET 11 JIT"
        : ".NET 11 AOT";

    public override ViewNode Build(ViewContext ctx) =>
        new Row
        {
            BuildSidebar(ctx),
            new Divider(),
            BuildMainContent(ctx),
        }
        .Fill()
        .Gap(0);

    private ViewNode BuildSidebar(ViewContext ctx)
    {
        var nav = new Column
        {
            new Text("MyDotNET Gallery").FontSize(18).Bold(),
            new Row
            {
                new Badge(_modeBadge),
                new Badge("Native GPU"),
            }
            .Gap(6),
            new Divider(),
        }
        .Width(210)
        .Gap(8);

        for (int i = 0; i < Categories.Length; i++)
        {
            int idx = i;
            string label = Categories[i];
            ViewNode btn = ActiveTab == idx
                ? new PrimaryButton(label, key: $"nav-{idx}").Width(180).OnClick(() => ActiveTab = idx)
                : new Button(label, key: $"nav-{idx}").Width(180).OnClick(() => ActiveTab = idx);
            nav.Add(btn);
        }

        nav.Add(new Spacer());
        nav.Add(new Text("Zero Electron • Zero WebView").FontSize(11).TextColor(ctx.Theme.TextMuted));
        nav.Add(new Text("Pure C# + MyGo Reactive UI").FontSize(11).TextColor(ctx.Theme.TextMuted));
        return nav;
    }

    private ViewNode BuildMainContent(ViewContext ctx)
    {
        var content = new Column
        {
            BuildPageHeader(ctx),
            new Divider(),
            ActiveTab switch
            {
                0 => BuildOverviewPage(ctx),
                1 => BuildButtonsPage(ctx),
                2 => BuildInputsPage(ctx),
                3 => BuildLayoutPage(ctx),
                _ => BuildHybridPage(ctx),
            },
        }
        .Grow(1)
        .Gap(14);

        return new ScrollView(key: "main-scroll")
        {
            content,
        }
        .Grow(1);
    }

    private ViewNode BuildPageHeader(ViewContext ctx)
    {
        (string title, string subtitle) = ActiveTab switch
        {
            0 => ("Overview", "MyGo Reactive GPU UI driven by modern object-oriented C# (.NET 11)."),
            1 => ("Buttons & Actions", "Standard buttons, primary CTAs, toggles, disabled states and hyperlinks."),
            2 => ("Inputs & Forms", "Go-hosted zero-latency IME inputs, sliders, steppers, switches and ratings."),
            3 => ("Layout & Feedback", "Containers, fieldsets, collapsibles, badges, dividers and spinners."),
            _ => ("Hybrid (Go + .NET 11)", "Bidirectional in-process RPC and native Go UI embedded inside C# views."),
        };

        return new Column
        {
            new Text(title).FontSize(26).Bold(),
            new Text(subtitle).FontSize(13).TextColor(ctx.Theme.TextMuted),
        }
        .Gap(4);
    }

    private ViewNode BuildOverviewPage(ViewContext ctx) =>
        new Column
        {
            new Fieldset("Architecture Highlights", key: "ov-arch")
            {
                new Text("• Pure Go host (no cgo) + .NET 11 in-process via symmetric Thin C-ABI").FontSize(13),
                new Text("• Same C# codebase runs under JIT (hostfxr) and ~1 MB Native AOT").FontSize(13),
                new Text("• Auto-generated 43 native widgets & 148 style modifiers from mygo/ui + mygo/style").FontSize(13),
                new Text("• Static frames incur zero replay overhead via mygo ui.Dynamic + ui.Signal").FontSize(13),
            },

            new Fieldset("Quick Interactive Check", key: "ov-quick")
            {
                new Row
                {
                    new PrimaryButton($"Clicked {ClickCount} times", key: "ov-btn")
                        .OnClick(() => ClickCount++),
                    new Button("Reset", key: "ov-reset")
                        .Disabled(ClickCount == 0)
                        .OnClick(() => ClickCount = 0),
                    new Spinner(),
                }
                .Gap(10),
                new Text($"Active runtime: {_modeBadge} ({RuntimeInformation.FrameworkDescription})")
                    .FontSize(12)
                    .TextColor(ctx.Theme.TextMuted),
            },
        }
        .Gap(14);

    private ViewNode BuildButtonsPage(ViewContext ctx) =>
        new Column
        {
            new Fieldset("Standard & Primary Buttons", key: "btn-group")
            {
                new Row
                {
                    new PrimaryButton("Primary Action", key: "btn-primary").OnClick(() => ClickCount++),
                    new Button("Secondary", key: "btn-secondary").OnClick(() => ClickCount++),
                    new Button("Disabled", key: "btn-disabled").Disabled(true),
                }
                .Gap(10),
                new Text($"Total button clicks: {ClickCount}").FontSize(13).Bold(),
            },

            new Fieldset("Toggle & Hyperlink", key: "btn-toggle-group")
            {
                new Row
                {
                    new Toggle(ToggleOn, ToggleOn ? "Notifications: ON" : "Notifications: OFF", key: "btn-toggle")
                        .OnChange(v => ToggleOn = v),
                    new Link("MyDotNET on GitHub", "https://github.com/wwiinnddyy/MyDotNET", key: "btn-link"),
                }
                .Gap(12),
                new Text($"Toggle state is currently: {(ToggleOn ? "Enabled" : "Disabled")}")
                    .FontSize(12)
                    .TextColor(ctx.Theme.TextMuted),
            },
        }
        .Gap(14);

    private ViewNode BuildInputsPage(ViewContext ctx) =>
        new Column
        {
            new Fieldset("Text & Search Inputs (Go-hosted IME)", key: "in-text")
            {
                new Row
                {
                    new Text("Single-line:").Width(95),
                    new TextInput(TextValue, key: "in-single")
                        .Width(320)
                        .OnChange(v => TextValue = v),
                }
                .Gap(8),
                new Row
                {
                    new Text("Search:").Width(95),
                    new SearchField(SearchQuery, key: "in-search")
                        .Width(320)
                        .OnChange(v => SearchQuery = v),
                }
                .Gap(8),
                new Text($"Live echo: \"{TextValue}\" | Query: \"{SearchQuery}\"")
                    .FontSize(12)
                    .TextColor(ctx.Theme.TextMuted),
            },

            new Fieldset("Boolean & Range Controls", key: "in-controls")
            {
                new Row
                {
                    new Checkbox(CheckboxChecked, "Enable Hardware GPU", key: "in-chk")
                        .OnChange(v => CheckboxChecked = v),
                    new Switch(SwitchOn, "Auto-Build on Dev", key: "in-sw")
                        .OnChange(v => SwitchOn = v),
                }
                .Gap(16),

                new Row
                {
                    new Text($"Slider ({SliderValue:F0}%):").Width(120),
                    new Slider(SliderValue, 0, 100, key: "in-slider")
                        .Width(260)
                        .OnChange(v => SliderValue = v),
                }
                .Gap(8),

                new Row
                {
                    new Text($"Stepper ({StepperValue:F0}):").Width(120),
                    new Stepper(StepperValue, 0, 20, 1, key: "in-stepper")
                        .OnChange(v => StepperValue = v),
                    new Text($"Rating ({RatingValue}/5):").Width(100),
                    new Rating(RatingValue, 5, key: "in-rating")
                        .OnChange(v => RatingValue = v),
                }
                .Gap(10),
            },

            new Fieldset("Multi-line TextArea", key: "in-area")
            {
                new TextArea(Notes, key: "in-textarea")
                    .Width(480)
                    .Height(84)
                    .OnChange(v => Notes = v),
            },
        }
        .Gap(14);

    private ViewNode BuildLayoutPage(ViewContext ctx) =>
        new Column
        {
            new Fieldset("Badges & Progress Indicator", key: "lay-badges")
            {
                new Row
                {
                    new Badge("Go 1.27"),
                    new Badge(".NET 11"),
                    new Badge("Pure Go / No cgo"),
                    new Badge("GPU Native"),
                    new Spinner(),
                }
                .Gap(8),
            },

            new Collapsible("Collapsible Section (click to toggle)", DetailsOpen, key: "lay-collapse")
            {
                new Column
                {
                    new Text("This section is rendered natively by mygo/ui Collapsible.").FontSize(13),
                    new Text("Its open/closed state stays in sync with C# [State] DetailsOpen.").FontSize(12).TextColor(ctx.Theme.TextMuted),
                }
                .Gap(6),
            }
            .OnChange(v => DetailsOpen = v),

            new Fieldset("Box & Flex Spacing", key: "lay-flex")
            {
                new Row
                {
                    new Box { new Text("Left Box").Bold() }.Width(140).Height(44).Center(),
                    new Spacer(),
                    new Box { new Text("Right Box").Bold() }.Width(140).Height(44).Center(),
                }
                .Gap(8),
            },
        }
        .Gap(14);

    private ViewNode BuildHybridPage(ViewContext ctx) =>
        new Column
        {
            new Fieldset("C# UI -> Go Backend RPC (In-Process)", key: "hyb-rpc")
            {
                new Row
                {
                    new PrimaryButton("Fetch Go Runtime Info", key: "hyb-fetch")
                        .OnClick(FetchGoRuntimeInfo),
                    new Badge("Zero HTTP / Zero Ports"),
                }
                .Gap(10),
                new Text(GoInfo).FontSize(13).Bold(),
            },

            new Fieldset("Go Native Widget Mounted Inside C# View (GoSlot)", key: "hyb-slot")
            {
                new Text("The interactive card below is written in pure Go (with its own ui.Signal) and mounted seamlessly inside this C# ViewComponent:")
                    .FontSize(12)
                    .TextColor(ctx.Theme.TextMuted),
                new GoSlot("go-native-panel", $"clicks={ClickCount};rating={RatingValue};mode={_modeBadge}"),
            },
        }
        .Gap(14);

    private void FetchGoRuntimeInfo()
    {
        byte[] resp = MyDotNETRuntime.InvokeHost(GalleryServices.GoSystemInfo, buf =>
        {
            buf.WriteString($"from={_modeBadge};clicks={ClickCount}");
        });
        var reader = new BinaryPayloadReader(resp);
        GoInfo = reader.ReadString();
    }
}

public static unsafe class NativeEntry
{
    private static readonly ViewHost _viewHost = new();

    private static void Bootstrap()
    {
        MyDotNETRuntime.AttachViewHost(_viewHost);
        _viewHost.Mount(1, new GalleryView());

        MyDotNETRuntime.RegisterService(GalleryServices.DotNetRuntimeInfo, (_, resp) =>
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
