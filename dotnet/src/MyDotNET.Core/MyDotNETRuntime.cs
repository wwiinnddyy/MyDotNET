using System.Collections.Concurrent;
using System.Runtime.InteropServices;

namespace MyDotNET.Core;

public delegate void RpcHandler(ReadOnlySpan<byte> request, NativeBuffer response);

public interface IViewHost
{
    int Render(uint viewId, int forceRebuild, out nint bufferPtr, out int bufferLen);
    int DispatchEvents(uint viewId, ReadOnlySpan<byte> events);
}

/// <summary>
/// Symmetric Thin C-ABI runtime shared identically by Native AOT and JIT (hostfxr).
/// </summary>
public static unsafe class MyDotNETRuntime
{
    // Go callbacks registered during Init
    private static delegate* unmanaged[Cdecl]<uint, byte*, int, byte**, int*, int> _hostDispatch;
    private static delegate* unmanaged[Cdecl]<void> _hostInvalidate;

    // Registered .NET services callable from Go
    private static readonly ConcurrentDictionary<uint, RpcHandler> _services = new();

    // Reusable unmanaged buffers for synchronous calls (main-thread / locked)
    private static readonly object _invokeLock = new();
    private static readonly NativeBuffer _invokeRespBuffer = new(4096);
    private static readonly NativeBuffer _hostCallReqBuffer = new(4096);

    // UI bridge plugged in by MyDotNET.UI
    private static IViewHost? _viewHost;

    public static void AttachViewHost(IViewHost host) => _viewHost = host;

    public static void RegisterService(uint methodId, RpcHandler handler)
    {
        _services[methodId] = handler;
    }

    public static void RequestRedraw()
    {
        if (_hostInvalidate != null)
        {
            _hostInvalidate();
        }
    }

    /// <summary>
    /// Synchronously invokes a Go service registered on the host side.
    /// </summary>
    public static byte[] InvokeHost(uint methodId, Action<NativeBuffer>? writeRequest = null)
    {
        if (_hostDispatch == null)
        {
            throw new InvalidOperationException("MyDotNET host is not initialized.");
        }

        lock (_invokeLock)
        {
            _hostCallReqBuffer.Reset();
            writeRequest?.Invoke(_hostCallReqBuffer);

            byte* respPtr = null;
            int respLen = 0;
            int rc = _hostDispatch(methodId, _hostCallReqBuffer.Pointer, _hostCallReqBuffer.Length, &respPtr, &respLen);
            if (rc != 0)
            {
                throw new InvalidOperationException($"Go host RPC failed (method={methodId}, code={rc}).");
            }

            if (respPtr == null || respLen <= 0)
            {
                return [];
            }

            return new ReadOnlySpan<byte>(respPtr, respLen).ToArray();
        }
    }

    public static int Init(nint hostDispatchPtr, nint hostInvalidatePtr, Action? onBootstrap = null)
    {
        try
        {
            _hostDispatch = (delegate* unmanaged[Cdecl]<uint, byte*, int, byte**, int*, int>)hostDispatchPtr;
            _hostInvalidate = (delegate* unmanaged[Cdecl]<void>)hostInvalidatePtr;
            onBootstrap?.Invoke();
            return 0;
        }
        catch
        {
            return -1;
        }
    }

    public static int InvokeFromHost(uint methodId, byte* reqPtr, int reqLen, byte** respPtr, int* respLen)
    {
        try
        {
            if (!_services.TryGetValue(methodId, out var handler))
            {
                *respPtr = null;
                *respLen = 0;
                return -404;
            }

            lock (_invokeLock)
            {
                _invokeRespBuffer.Reset();
                var reqSpan = (reqPtr != null && reqLen > 0)
                    ? new ReadOnlySpan<byte>(reqPtr, reqLen)
                    : ReadOnlySpan<byte>.Empty;

                handler(reqSpan, _invokeRespBuffer);
                *respPtr = _invokeRespBuffer.Pointer;
                *respLen = _invokeRespBuffer.Length;
                return 0;
            }
        }
        catch
        {
            *respPtr = null;
            *respLen = 0;
            return -500;
        }
    }

    public static int RenderFromHost(uint viewId, int forceRebuild, byte** outBufPtr, int* outBufLen)
    {
        if (_viewHost == null)
        {
            *outBufPtr = null;
            *outBufLen = 0;
            return -1;
        }

        try
        {
            int status = _viewHost.Render(viewId, forceRebuild, out nint ptr, out int len);
            *outBufPtr = (byte*)ptr;
            *outBufLen = len;
            return status;
        }
        catch
        {
            *outBufPtr = null;
            *outBufLen = 0;
            return -500;
        }
    }

    public static int DispatchEventsFromHost(uint viewId, byte* eventsPtr, int eventsLen)
    {
        if (_viewHost == null) return -1;
        try
        {
            var span = (eventsPtr != null && eventsLen > 0)
                ? new ReadOnlySpan<byte>(eventsPtr, eventsLen)
                : ReadOnlySpan<byte>.Empty;
            return _viewHost.DispatchEvents(viewId, span);
        }
        catch
        {
            return -500;
        }
    }

    public static void Free(byte* ptr)
    {
        if (ptr != null)
        {
            NativeMemory.Free(ptr);
        }
    }
}
