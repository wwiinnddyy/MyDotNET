using System.Runtime.InteropServices;
using System.Text;

namespace MyDotNET.Core;

/// <summary>
/// Reusable unmanaged byte buffer owned by .NET, never moved by GC.
/// Safe to lend as a read-only pointer to Go during synchronous FFI calls.
/// </summary>
public sealed unsafe class NativeBuffer : IDisposable
{
    private byte* _ptr;
    private int _capacity;
    private int _length;

    public NativeBuffer(int initialCapacity = 4096)
    {
        _capacity = Math.Max(64, initialCapacity);
        _ptr = (byte*)NativeMemory.Alloc((nuint)_capacity);
    }

    public byte* Pointer => _ptr;
    public int Length => _length;

    public void Reset() => _length = 0;

    public void EnsureCapacity(int additionalBytes)
    {
        int required = _length + additionalBytes;
        if (required <= _capacity) return;

        int next = _capacity;
        while (next < required) next *= 2;

        _ptr = (byte*)NativeMemory.Realloc(_ptr, (nuint)next);
        _capacity = next;
    }

    public void WriteByte(byte value)
    {
        EnsureCapacity(1);
        _ptr[_length++] = value;
    }

    public void WriteUInt32(uint value)
    {
        EnsureCapacity(4);
        MemoryMarshal.Write(new Span<byte>(_ptr + _length, 4), in value);
        _length += 4;
    }

    public void WriteInt32(int value)
    {
        EnsureCapacity(4);
        MemoryMarshal.Write(new Span<byte>(_ptr + _length, 4), in value);
        _length += 4;
    }

    public void PatchInt32(int offset, int value)
    {
        MemoryMarshal.Write(new Span<byte>(_ptr + offset, 4), in value);
    }

    public void WriteSingle(float value)
    {
        EnsureCapacity(4);
        MemoryMarshal.Write(new Span<byte>(_ptr + _length, 4), in value);
        _length += 4;
    }

    public void WriteBytes(ReadOnlySpan<byte> data)
    {
        WriteInt32(data.Length);
        if (data.Length == 0) return;
        EnsureCapacity(data.Length);
        data.CopyTo(new Span<byte>(_ptr + _length, data.Length));
        _length += data.Length;
    }

    public void WriteRaw(ReadOnlySpan<byte> data)
    {
        if (data.Length == 0) return;
        EnsureCapacity(data.Length);
        data.CopyTo(new Span<byte>(_ptr + _length, data.Length));
        _length += data.Length;
    }

    public void WriteString(string? value)
    {
        if (string.IsNullOrEmpty(value))
        {
            WriteInt32(0);
            return;
        }

        int byteCount = Encoding.UTF8.GetByteCount(value);
        WriteInt32(byteCount);
        EnsureCapacity(byteCount);
        Encoding.UTF8.GetBytes(value, new Span<byte>(_ptr + _length, byteCount));
        _length += byteCount;
    }

    public void Dispose()
    {
        if (_ptr != null)
        {
            NativeMemory.Free(_ptr);
            _ptr = null;
            _capacity = 0;
            _length = 0;
        }
        GC.SuppressFinalize(this);
    }

    ~NativeBuffer() => Dispose();
}

/// <summary>
/// Zero-allocation reader over an unmanaged byte span received from Go.
/// </summary>
public ref struct BinaryPayloadReader
{
    private readonly ReadOnlySpan<byte> _span;
    private int _offset;

    public BinaryPayloadReader(ReadOnlySpan<byte> span)
    {
        _span = span;
        _offset = 0;
    }

    public bool HasMore => _offset < _span.Length;

    public byte ReadByte() => _span[_offset++];

    public uint ReadUInt32()
    {
        uint v = MemoryMarshal.Read<uint>(_span.Slice(_offset, 4));
        _offset += 4;
        return v;
    }

    public int ReadInt32()
    {
        int v = MemoryMarshal.Read<int>(_span.Slice(_offset, 4));
        _offset += 4;
        return v;
    }

    public string ReadString()
    {
        int len = ReadInt32();
        if (len <= 0) return string.Empty;
        string s = Encoding.UTF8.GetString(_span.Slice(_offset, len));
        _offset += len;
        return s;
    }
}
