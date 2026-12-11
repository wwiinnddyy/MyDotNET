using System.Collections;

namespace MyDotNET.UI;

[AttributeUsage(AttributeTargets.Field)]
public sealed class StateAttribute : Attribute;

public sealed class ViewContext
{
    public uint ViewId { get; init; }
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

// Binary command buffer opcodes (kept in sync with Go host/uibridge)
public static class UiOpcode
{
    public const byte Column = 1;
    public const byte Row = 2;
    public const byte Text = 3;
    public const byte Button = 4;
    public const byte PrimaryButton = 5;
    public const byte GoSlot = 6;
    public const byte EndChildren = 0xFF;
}

[Flags]
public enum NodeFlags : uint
{
    None = 0,
    Fill = 1 << 0,
    Center = 1 << 1,
    Bold = 1 << 2,
    Disabled = 1 << 3,
    HasGap = 1 << 4,
    HasWidth = 1 << 5,
    HasHeight = 1 << 6,
    HasFontSize = 1 << 7,
    HasKey = 1 << 8,
    HasLabel = 1 << 9,
    HasOnClick = 1 << 10,
}

public abstract class ViewNode
{
    internal NodeFlags Flags;
    internal float GapValue;
    internal float WidthValue;
    internal float HeightValue;
    internal float FontSizeValue;
    internal string? KeyValue;
    internal string? LabelValue;
    internal Action? OnClickHandler;

    public abstract byte Opcode { get; }
}

public static class ViewNodeModifiers
{
    public static T Fill<T>(this T node) where T : ViewNode { node.Flags |= NodeFlags.Fill; return node; }
    public static T Center<T>(this T node) where T : ViewNode { node.Flags |= NodeFlags.Center; return node; }
    public static T Bold<T>(this T node) where T : ViewNode { node.Flags |= NodeFlags.Bold; return node; }
    public static T Disabled<T>(this T node, bool disabled = true) where T : ViewNode
    {
        if (disabled) node.Flags |= NodeFlags.Disabled;
        else node.Flags &= ~NodeFlags.Disabled;
        return node;
    }

    public static T Gap<T>(this T node, float px) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasGap;
        node.GapValue = px;
        return node;
    }

    public static T Width<T>(this T node, float px) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasWidth;
        node.WidthValue = px;
        return node;
    }

    public static T Height<T>(this T node, float px) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasHeight;
        node.HeightValue = px;
        return node;
    }

    public static T FontSize<T>(this T node, float px) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasFontSize;
        node.FontSizeValue = px;
        return node;
    }

    public static T Key<T>(this T node, string key) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasKey;
        node.KeyValue = key;
        return node;
    }

    public static T Label<T>(this T node, string label) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasLabel;
        node.LabelValue = label;
        return node;
    }

    public static T OnClick<T>(this T node, Action handler) where T : ViewNode
    {
        node.Flags |= NodeFlags.HasOnClick;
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

public sealed class Column : ContainerNode
{
    public override byte Opcode => UiOpcode.Column;
}

public sealed class Row : ContainerNode
{
    public override byte Opcode => UiOpcode.Row;
}

public sealed class Text(string content) : ViewNode
{
    public string Content { get; } = content;
    public override byte Opcode => UiOpcode.Text;
}

public sealed class Button : ViewNode
{
    public string Text { get; }
    public override byte Opcode => UiOpcode.Button;

    public Button(string text, string? key = null)
    {
        Text = text;
        if (!string.IsNullOrEmpty(key)) this.Key(key);
    }
}

public sealed class PrimaryButton : ViewNode
{
    public string Text { get; }
    public override byte Opcode => UiOpcode.PrimaryButton;

    public PrimaryButton(string text, string? key = null)
    {
        Text = text;
        if (!string.IsNullOrEmpty(key)) this.Key(key);
    }
}

/// <summary>
/// Embeds a native Go mygo/ui component inside a C# ViewComponent tree.
/// </summary>
public sealed class GoSlot(string slotName, string? props = null) : ViewNode
{
    public string SlotName { get; } = slotName;
    public string? Props { get; } = props;
    public override byte Opcode => UiOpcode.GoSlot;
}
