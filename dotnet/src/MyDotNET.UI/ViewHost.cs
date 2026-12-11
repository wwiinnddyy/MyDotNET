using System.Collections.Concurrent;
using System.Runtime.InteropServices;
using MyDotNET.Core;

namespace MyDotNET.UI;

internal static class UiEventKind
{
    public const byte Click = 1;
    public const byte ChangeString = 2;
    public const byte ChangeBool = 3;
    public const byte ChangeFloat = 4;
    public const byte ChangeInt = 5;
}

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
        public NativeBuffer Buffer { get; } = new(8192);
        public List<Action> ClickHandlers { get; } = [];
        public List<Action<string>> StringHandlers { get; } = [];
        public List<Action<bool>> BoolHandlers { get; } = [];
        public List<Action<float>> FloatHandlers { get; } = [];
        public List<Action<int>> IntHandlers { get; } = [];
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
            return 0; // Clean frame: Go replays cached command buffer
        }

        mounted.Buffer.Reset();
        mounted.ClickHandlers.Clear();
        mounted.StringHandlers.Clear();
        mounted.BoolHandlers.Clear();
        mounted.FloatHandlers.Clear();
        mounted.IntHandlers.Clear();

        var root = mounted.Component.Build(mounted.Context);
        EncodeNode(mounted, root);
        mounted.Component.ClearDirty();

        bufferPtr = (nint)mounted.Buffer.Pointer;
        bufferLen = mounted.Buffer.Length;
        return 1;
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
            switch (kind)
            {
                case UiEventKind.Click:
                    if (handlerId < (uint)mounted.ClickHandlers.Count)
                        mounted.ClickHandlers[(int)handlerId].Invoke();
                    break;
                case UiEventKind.ChangeString:
                {
                    string val = reader.ReadString();
                    if (handlerId < (uint)mounted.StringHandlers.Count)
                        mounted.StringHandlers[(int)handlerId].Invoke(val);
                    break;
                }
                case UiEventKind.ChangeBool:
                {
                    bool val = reader.ReadByte() != 0;
                    if (handlerId < (uint)mounted.BoolHandlers.Count)
                        mounted.BoolHandlers[(int)handlerId].Invoke(val);
                    break;
                }
                case UiEventKind.ChangeFloat:
                {
                    int bits = reader.ReadInt32();
                    float val = BitConverter.Int32BitsToSingle(bits);
                    if (handlerId < (uint)mounted.FloatHandlers.Count)
                        mounted.FloatHandlers[(int)handlerId].Invoke(val);
                    break;
                }
                case UiEventKind.ChangeInt:
                {
                    int val = reader.ReadInt32();
                    if (handlerId < (uint)mounted.IntHandlers.Count)
                        mounted.IntHandlers[(int)handlerId].Invoke(val);
                    break;
                }
            }
        }

        return 0;
    }

    private static void EncodeNode(MountedView mounted, ViewNode node)
    {
        var buf = mounted.Buffer;
        // 1. Widget opcode (uint16)
        WriteUInt16(buf, node.Opcode);

        // 2. Optional key
        buf.WriteString(node.KeyValue);

        // 3. Event header byte: bit0 = hasClick, bits 1..3 = changeKind (0..5)
        byte eventFlags = 0;
        if (node.OnClickHandler != null) eventFlags |= 1;

        byte changeKind = 0;
        uint changeHandlerId = 0;
        if (node.OnStringChangeHandler != null)
        {
            changeKind = UiEventKind.ChangeString;
            changeHandlerId = (uint)mounted.StringHandlers.Count;
            mounted.StringHandlers.Add(node.OnStringChangeHandler);
        }
        else if (node.OnBoolChangeHandler != null)
        {
            changeKind = UiEventKind.ChangeBool;
            changeHandlerId = (uint)mounted.BoolHandlers.Count;
            mounted.BoolHandlers.Add(node.OnBoolChangeHandler);
        }
        else if (node.OnFloatChangeHandler != null)
        {
            changeKind = UiEventKind.ChangeFloat;
            changeHandlerId = (uint)mounted.FloatHandlers.Count;
            mounted.FloatHandlers.Add(node.OnFloatChangeHandler);
        }
        else if (node.OnIntChangeHandler != null)
        {
            changeKind = UiEventKind.ChangeInt;
            changeHandlerId = (uint)mounted.IntHandlers.Count;
            mounted.IntHandlers.Add(node.OnIntChangeHandler);
        }
        eventFlags |= (byte)(changeKind << 1);
        buf.WriteByte(eventFlags);

        if (node.OnClickHandler != null)
        {
            uint clickId = (uint)mounted.ClickHandlers.Count;
            mounted.ClickHandlers.Add(node.OnClickHandler);
            buf.WriteUInt32(clickId);
        }
        if (changeKind != 0)
        {
            buf.WriteUInt32(changeHandlerId);
        }

        // 4. Modifier stream: uint16 count + int32 byteLen + [uint16 modOp, args...]
        ushort modCount = (ushort)(node.Modifiers?.Count ?? 0);
        WriteUInt16(buf, modCount);
        if (node.Modifiers != null && modCount > 0)
        {
            int lenOffset = buf.Length;
            buf.WriteInt32(0); // placeholder for modByteLen
            int startOffset = buf.Length;
            for (int i = 0; i < node.Modifiers.Count; i++)
            {
                var mod = node.Modifiers[i];
                WriteUInt16(buf, mod.ModOp);
                mod.WriteArgs(buf);
            }
            int modByteLen = buf.Length - startOffset;
            buf.PatchInt32(lenOffset, modByteLen);
        }
        else
        {
            buf.WriteInt32(0);
        }

        // 5. Widget-specific payload
        node.EncodePayload(buf);

        // 6. Children stream (if container)
        if (node is ContainerNode container && node.HasChildrenFlag)
        {
            for (int i = 0; i < container.Children.Count; i++)
            {
                EncodeNode(mounted, container.Children[i]);
            }
            WriteUInt16(buf, GeneratedWidgetOp.EndChildren);
        }
    }

    private static void WriteUInt16(NativeBuffer buf, ushort v)
    {
        buf.WriteByte((byte)(v & 0xFF));
        buf.WriteByte((byte)(v >> 8));
    }
}
