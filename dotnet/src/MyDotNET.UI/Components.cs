using System.Collections;
using MyDotNET.Core;

namespace MyDotNET.UI;

[AttributeUsage(AttributeTargets.Field)]
public sealed class StateAttribute : Attribute;

public readonly record struct UiColor(byte R, byte G, byte B, byte A = 255)
{
    public static UiColor Transparent => new(0, 0, 0, 0);
    public static UiColor Rgb(byte r, byte g, byte b) => new(r, g, b, 255);
    public static UiColor Rgba(byte r, byte g, byte b, float alpha) => new(r, g, b, (byte)Math.Clamp(alpha * 255f, 0f, 255f));

    public uint Pack() => (uint)R | ((uint)G << 8) | ((uint)B << 16) | ((uint)A << 24);
    public static UiColor Unpack(uint v) => new((byte)(v & 0xFF), (byte)((v >> 8) & 0xFF), (byte)((v >> 16) & 0xFF), (byte)((v >> 24) & 0xFF));
}

public sealed class UiTheme
{
    public bool Dark { get; init; }
    public UiColor Background { get; init; } = UiColor.Rgb(245, 245, 247);
    public UiColor Surface { get; init; } = UiColor.Rgb(255, 255, 255);
    public UiColor Border { get; init; } = UiColor.Rgb(209, 209, 214);
    public UiColor Text { get; init; } = UiColor.Rgb(28, 28, 30);
    public UiColor TextMuted { get; init; } = UiColor.Rgb(110, 110, 115);
    public UiColor Accent { get; init; } = UiColor.Rgb(0, 122, 255);
    public UiColor AccentText { get; init; } = UiColor.Rgb(255, 255, 255);
    public UiColor Danger { get; init; } = UiColor.Rgb(255, 59, 48);
    public UiColor Warning { get; init; } = UiColor.Rgb(255, 149, 0);
    public UiColor Success { get; init; } = UiColor.Rgb(52, 199, 89);
}

public sealed class ViewContext
{
    public uint ViewId { get; init; }
    public UiTheme Theme { get; internal set; } = new();
}

public abstract class ViewComponent
{
    private volatile bool _dirty = true;
    private Action? _onDirty;

    internal void BindInvalidator(Action onDirty) => _onDirty = onDirty;

    public bool IsDirty => _dirty;

    protected void MarkDirty()
    {
        _dirty = true;
        _onDirty?.Invoke();
    }

    internal void ClearDirty() => _dirty = false;

    public abstract ViewNode Build(ViewContext ctx);
}

internal readonly record struct ModifierEntry(ushort ModOp, Action<NativeBuffer> WriteArgs);

public abstract class ViewNode
{
    internal string? KeyValue;
    internal Action? OnClickHandler { get; set; }
    internal Action<string>? OnStringChangeHandler { get; set; }
    internal Action<bool>? OnBoolChangeHandler { get; set; }
    internal Action<float>? OnFloatChangeHandler { get; set; }
    internal Action<int>? OnIntChangeHandler { get; set; }
    internal List<ModifierEntry>? Modifiers;

    public abstract ushort Opcode { get; }
    internal virtual bool HasChildrenFlag => false;

    internal void AddModifier(ushort modOp, Action<NativeBuffer> writeArgs)
    {
        Modifiers ??= [];
        Modifiers.Add(new ModifierEntry(modOp, writeArgs));
    }

    internal abstract void EncodePayload(NativeBuffer buf);
}

public static class CoreNodeModifiers
{
    public static T Key<T>(this T node, string key) where T : ViewNode
    {
        node.KeyValue = key;
        return node;
    }

    public static T OnClick<T>(this T node, Action handler) where T : ViewNode
    {
        node.OnClickHandler = handler;
        return node;
    }
}

public abstract class ContainerNode : ViewNode, IEnumerable<ViewNode>
{
    internal readonly List<ViewNode> Children = [];

    public void Add(ViewNode child) => Children.Add(child);

    public IEnumerator<ViewNode> GetEnumerator() => Children.GetEnumerator();
    IEnumerator IEnumerable.GetEnumerator() => GetEnumerator();
}

/// <summary>
/// Embeds a native Go mygo/ui component inside a C# ViewComponent tree.
/// </summary>
public sealed class GoSlot(string slotName, string? props = null) : ViewNode
{
    public string SlotName { get; } = slotName;
    public string? Props { get; } = props;
    public override ushort Opcode => GeneratedWidgetOp.GoSlot;

    internal override void EncodePayload(NativeBuffer buf)
    {
        buf.WriteString(SlotName);
        buf.WriteString(Props);
    }
}
