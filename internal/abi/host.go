package abi

import (
	"encoding/binary"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/wwiinnddyy/MyDotNET/internal/loader"
)

// ServiceHandler handles a synchronous binary RPC call originating from .NET.
type ServiceHandler func(req []byte) ([]byte, error)

// Host manages the bidirectional Thin C-ABI connection between Go and .NET 11.
type Host struct {
	syms *loader.Symbols

	mu           sync.RWMutex
	services     map[uint32]ServiceHandler
	onInvalidate func()

	// Reusable response buffer for synchronous .NET -> Go RPC calls.
	// Protected by respMu; valid only during the synchronous callback invocation.
	respMu  sync.Mutex
	respBuf []byte

	// Keep callbacks alive for the lifetime of the Host.
	dispatchCB   uintptr
	invalidateCB uintptr
}

// NewHost loads the .NET 11 module (AOT or JIT) and initializes the symmetric ABI.
func NewHost(cfg loader.Config) (*Host, error) {
	syms, err := loader.Load(cfg)
	if err != nil {
		return nil, err
	}

	h := &Host{
		syms:     syms,
		services: make(map[uint32]ServiceHandler),
	}

	h.dispatchCB = purego.NewCallback(func(methodID uint32, reqPtr uintptr, reqLen int32, respPtrOut, respLenOut uintptr) uintptr {
		return uintptr(uint32(h.handleFromDotNet(methodID, reqPtr, reqLen, respPtrOut, respLenOut)))
	})
	h.invalidateCB = purego.NewCallback(func() uintptr {
		h.mu.RLock()
		fn := h.onInvalidate
		h.mu.RUnlock()
		if fn != nil {
			fn()
		}
		return 0
	})

	if rc := syms.Init(h.dispatchCB, h.invalidateCB); rc != 0 {
		return nil, fmt.Errorf("abi: mydotnet_init failed with code %d", rc)
	}

	return h, nil
}

// RegisterService exposes a Go service method callable from .NET.
func (h *Host) RegisterService(methodID uint32, handler ServiceHandler) {
	h.mu.Lock()
	h.services[methodID] = handler
	h.mu.Unlock()
}

// SetInvalidateHandler sets the callback invoked when .NET marks UI state dirty.
func (h *Host) SetInvalidateHandler(fn func()) {
	h.mu.Lock()
	h.onInvalidate = fn
	h.mu.Unlock()
}

// Invoke calls a registered .NET service method synchronously with binary payload.
func (h *Host) Invoke(methodID uint32, req []byte) ([]byte, error) {
	var reqPtr uintptr
	if len(req) > 0 {
		reqPtr = uintptr(unsafe.Pointer(&req[0]))
	}
	var respPtr uintptr
	var respLen int32

	rc := h.syms.Invoke(
		methodID,
		reqPtr,
		int32(len(req)),
		uintptr(unsafe.Pointer(&respPtr)),
		uintptr(unsafe.Pointer(&respLen)),
	)
	if rc != 0 {
		return nil, fmt.Errorf("abi: .NET invoke method %d failed with code %d", methodID, rc)
	}
	if respPtr == 0 || respLen <= 0 {
		return nil, nil
	}

	// Copy out immediately so Go never retains a pointer into .NET's unmanaged buffer.
	out := make([]byte, int(respLen))
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(respPtr)), int(respLen)))
	return out, nil
}

// Render requests the latest UI Command Buffer for viewID.
// Returns (buf, rebuilt, err). If rebuilt == false, caller should replay cached buffer.
func (h *Host) Render(viewID uint32, forceRebuild bool) ([]byte, bool, error) {
	var force int32
	if forceRebuild {
		force = 1
	}
	var outPtr uintptr
	var outLen int32

	rc := h.syms.Render(
		viewID,
		force,
		uintptr(unsafe.Pointer(&outPtr)),
		uintptr(unsafe.Pointer(&outLen)),
	)
	if rc < 0 {
		return nil, false, fmt.Errorf("abi: render view %d failed with code %d", viewID, rc)
	}
	if rc == 0 || outPtr == 0 || outLen <= 0 {
		return nil, false, nil
	}

	buf := make([]byte, int(outLen))
	copy(buf, unsafe.Slice((*byte)(unsafe.Pointer(outPtr)), int(outLen)))
	return buf, true, nil
}

// DispatchEvents sends batched UI events back to .NET for viewID.
func (h *Host) DispatchEvents(viewID uint32, events []byte) error {
	if len(events) == 0 {
		return nil
	}
	rc := h.syms.DispatchEvents(
		viewID,
		uintptr(unsafe.Pointer(&events[0])),
		int32(len(events)),
	)
	if rc != 0 {
		return fmt.Errorf("abi: dispatch events for view %d failed with code %d", viewID, rc)
	}
	return nil
}

func (h *Host) handleFromDotNet(methodID uint32, reqPtr uintptr, reqLen int32, respPtrOut, respLenOut uintptr) int32 {
	h.mu.RLock()
	handler := h.services[methodID]
	h.mu.RUnlock()

	if handler == nil {
		writeOutPtrs(respPtrOut, respLenOut, 0, 0)
		return -404
	}

	var req []byte
	if reqPtr != 0 && reqLen > 0 {
		req = make([]byte, int(reqLen))
		copy(req, unsafe.Slice((*byte)(unsafe.Pointer(reqPtr)), int(reqLen)))
	}

	resp, err := handler(req)
	if err != nil {
		writeOutPtrs(respPtrOut, respLenOut, 0, 0)
		return -500
	}

	h.respMu.Lock()
	h.respBuf = append(h.respBuf[:0], resp...)
	var ptr uintptr
	if len(h.respBuf) > 0 {
		ptr = uintptr(unsafe.Pointer(&h.respBuf[0]))
	}
	writeOutPtrs(respPtrOut, respLenOut, ptr, int32(len(h.respBuf)))
	h.respMu.Unlock()
	return 0
}

func writeOutPtrs(ptrOut, lenOut, ptr uintptr, length int32) {
	if ptrOut != 0 {
		*(*uintptr)(unsafe.Pointer(ptrOut)) = ptr
	}
	if lenOut != 0 {
		*(*int32)(unsafe.Pointer(lenOut)) = length
	}
}

// Helpers for compact binary string encoding matching MyDotNET.Core.NativeBuffer.
func EncodeString(s string) []byte {
	b := make([]byte, 4+len(s))
	binary.LittleEndian.PutUint32(b[:4], uint32(len(s)))
	copy(b[4:], s)
	return b
}

func DecodeString(b []byte) string {
	if len(b) < 4 {
		return ""
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	if n <= 0 || 4+n > len(b) {
		return ""
	}
	return string(b[4 : 4+n])
}
