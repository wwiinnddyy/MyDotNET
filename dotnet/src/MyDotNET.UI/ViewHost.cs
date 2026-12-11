using System.Collections.Concurrent;
using MyDotNET.Core;

namespace MyDotNET.UI;

/// <summary>
/// Manages mounted C# ViewComponents, encodes dirty component trees into a reusable
/// unmanaged CommandBuffer, and dispatches batched UI events returned from Go.
/// </summary>
public sealed unsafe class ViewHost : IViewHost
{
    private sealed class MountedView(uint id, ViewComponent component)
    {
        public uint Id { get; } = id;
        public ViewComponent Component { get; } = component;
        public ViewContext Context { get; } = new() { ViewId = id };
        public NativeBuffer Buffer { get; } = new(4096);
        public List<Action> ClickHandlers { get; } = [];
    }

    private readonly ConcurrentDictionary<uint, MountedView> _views = new();

    public void Mount(uint viewId, ViewComponent component)
    {
        var mounted = new MountedView(viewId, component);
        component.BindInvalidator(MyDotNETRuntime.RequestRedraw);
        _views[viewId] = mounted;
    }

    public int Render(uint viewId, int forceRebuild, out nint bufferPtr, out int bufferLen)
    {
        if (!_views.TryGetValue(viewId, out var mounted))
        {
            bufferPtr = 0;
            bufferLen = 0;
            return -404;
        }

        if (!mounted.Component.IsDirty && forceRebuild == 0)
        {
            bufferPtr = 0;
            bufferLen = 0;
            return 0; // Not dirty; Go can replay cached command buffer
        }

        mounted.Buffer.Reset();
        mounted.ClickHandlers.Clear();

        var root = mounted.Component.Build(mounted.Context);
        EncodeNode(mounted, root);
        mounted.Component.ClearDirty();

        bufferPtr = (nint)mounted.Buffer.Pointer;
        bufferLen = mounted.Buffer.Length;
        return 1; // Rebuilt
    }

    public int DispatchEvents(uint viewId, ReadOnlySpan<byte> events)
    {
        if (!_views.TryGetValue(viewId, out var mounted))
        {
            return -404;
        }

        var reader = new BinaryPayloadReader(events);
        while (reader.HasMore)
        {
            byte kind = reader.ReadByte();
            uint handlerId = reader.ReadUInt32();
            if (kind == 1 && handlerId < (uint)mounted.ClickHandlers.Count)
            {
                mounted.ClickHandlers[(int)handlerId].Invoke();
            }
        }

        return 0;
    }

    private static void EncodeNode(MountedView mounted, ViewNode node)
    {
        var buf = mounted.Buffer;
        buf.WriteByte(node.Opcode);
        buf.WriteUInt32((uint)node.Flags);

        if ((node.Flags & NodeFlags.HasGap) != 0) buf.WriteSingle(node.GapValue);
        if ((node.Flags & NodeFlags.HasWidth) != 0) buf.WriteSingle(node.WidthValue);
        if ((node.Flags & NodeFlags.HasHeight) != 0) buf.WriteSingle(node.HeightValue);
        if ((node.Flags & NodeFlags.HasFontSize) != 0) buf.WriteSingle(node.FontSizeValue);
        if ((node.Flags & NodeFlags.HasKey) != 0) buf.WriteString(node.KeyValue);
        if ((node.Flags & NodeFlags.HasLabel) != 0) buf.WriteString(node.LabelValue);
        if ((node.Flags & NodeFlags.HasOnClick) != 0 && node.OnClickHandler != null)
        {
            uint handlerId = (uint)mounted.ClickHandlers.Count;
            mounted.ClickHandlers.Add(node.OnClickHandler);
            buf.WriteUInt32(handlerId);
        }

        switch (node)
        {
            case Text t:
                buf.WriteString(t.Content);
                break;
            case Button b:
                buf.WriteString(b.Text);
                break;
            case PrimaryButton pb:
                buf.WriteString(pb.Text);
                break;
            case GoSlot gs:
                buf.WriteString(gs.SlotName);
                buf.WriteString(gs.Props);
                break;
            case ContainerNode container:
                foreach (var child in container.Children)
                {
                    EncodeNode(mounted, child);
                }
                buf.WriteByte(UiOpcode.EndChildren);
                break;
        }
    }
}
